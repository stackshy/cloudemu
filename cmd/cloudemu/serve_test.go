//go:build unix

package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus/v2"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/serveflags"
)

// TestServeOutOfProcess runs the binary as a separate process and drives real
// cloud SDK clients against the listening sockets, the way an actual user runs
// `cloudemu serve` and points an app at it. It exercises the HTTP path (AWS)
// and the HTTPS path (Azure) end to end.
func TestServeOutOfProcess(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther))
	admin := inst.Admin()

	t.Run("aws-s3-over-http", func(t *testing.T) {
		ctx := context.Background()
		client := awsS3(inst)

		if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("demo")}); err != nil {
			t.Fatalf("CreateBucket over the socket: %v", err)
		}
		out, err := client.ListBuckets(ctx, &s3.ListBucketsInput{})
		if err != nil {
			t.Fatalf("ListBuckets: %v", err)
		}
		if len(out.Buckets) != 1 || aws.ToString(out.Buckets[0].Name) != "demo" {
			t.Fatalf("ListBuckets = %+v, want [demo]", out.Buckets)
		}
	})

	t.Run("azure-arm-over-self-signed-https", func(t *testing.T) {
		ctx := context.Background()
		// A client that trusts the certificate the listener serves, as a real
		// user does by installing it.
		httpClient := inst.HTTPClient()
		azureEndpoint := inst.URL[servetest.Azure]
		opts := sdkconfig.AzureClientOptions(azureEndpoint, httpClient)

		cf, err := armservicebus.NewClientFactory(serveflags.DefaultAzureSubscription, sdkconfig.AzureCredential(), opts)
		if err != nil {
			t.Fatal(err)
		}
		client := cf.NewNamespacesClient()

		// Real Azure rejects a resource operation scoped to a resource group that
		// does not exist, so create the group first (as a real user would).
		rgURL := azureEndpoint + "/subscriptions/" + serveflags.DefaultAzureSubscription + "/resourcegroups/rg-1?api-version=2021-04-01"
		rgReq, err := http.NewRequestWithContext(ctx, http.MethodPut, rgURL, strings.NewReader(`{"location":"eastus"}`))
		if err != nil {
			t.Fatalf("new RG request: %v", err)
		}
		rgReq.Header.Set("Content-Type", "application/json")
		rgResp, err := httpClient.Do(rgReq)
		if err != nil {
			t.Fatalf("create RG over HTTPS: %v", err)
		}
		_ = rgResp.Body.Close()
		if rgResp.StatusCode != http.StatusOK && rgResp.StatusCode != http.StatusCreated {
			t.Fatalf("create RG rg-1 = %d, want 200/201", rgResp.StatusCode)
		}

		poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "ns-demo", armservicebus.SBNamespace{
			Location: to.Ptr("eastus"),
		}, nil)
		if err != nil {
			t.Fatalf("BeginCreateOrUpdate over HTTPS: %v", err)
		}
		if _, err := poller.PollUntilDone(ctx, nil); err != nil {
			t.Fatalf("poll: %v", err)
		}
		got, err := client.Get(ctx, "rg-1", "ns-demo", nil)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.Name == nil || *got.Name != "ns-demo" {
			t.Fatalf("Get namespace = %+v, want ns-demo", got.SBNamespace)
		}
	})

	// #244 acceptance: seed resources (via the real SDK), reset, confirm empty.
	t.Run("admin-reset-clears-state", func(t *testing.T) {
		ctx := context.Background()
		client := awsS3(inst)

		if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("reset-me")}); err != nil {
			t.Fatalf("CreateBucket: %v", err)
		}
		before, err := client.ListBuckets(ctx, &s3.ListBucketsInput{})
		if err != nil {
			t.Fatal(err)
		}
		if len(before.Buckets) == 0 {
			t.Fatal("expected at least the bucket we just created before reset")
		}

		// A second provider, to prove reset is global: a POST to the AWS port
		// must also clear GCP state.
		gcs := gcpStorage(t, inst)
		if err := gcs.Bucket("gcp-reset-me").Create(ctx, "cloudemu-local", nil); err != nil {
			t.Fatalf("GCS Bucket.Create: %v", err)
		}
		if _, err := gcs.Bucket("gcp-reset-me").Attrs(ctx); err != nil {
			t.Fatalf("GCS bucket should exist before reset: %v", err)
		}

		if err := admin.Reset(ctx); err != nil {
			t.Fatalf("POST /_cloudemu/reset: %v", err)
		}

		after, err := client.ListBuckets(ctx, &s3.ListBucketsInput{})
		if err != nil {
			t.Fatalf("ListBuckets after reset: %v", err)
		}
		if len(after.Buckets) != 0 {
			t.Fatalf("after reset the backend still has %d buckets, want 0", len(after.Buckets))
		}
		// GCP was reset too, even though we POSTed to the AWS port.
		if _, err := gcs.Bucket("gcp-reset-me").Attrs(ctx); err == nil {
			t.Fatal("GCP bucket survived a reset issued on the AWS port — reset is not global")
		}
	})

	// Concurrent resets must serialise and stay consistent, not deadlock or
	// corrupt the swap: this exercises the rebuild mutex.
	t.Run("admin-reset-concurrent", func(t *testing.T) {
		var wg sync.WaitGroup
		errs := make(chan error, 6)
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := admin.Reset(context.Background()); err != nil {
					errs <- err
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent reset failed: %v", err)
		}

		// The server is still usable after the storm of resets.
		ctx := context.Background()
		client := awsS3(inst)
		if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("post-storm")}); err != nil {
			t.Fatalf("server unusable after concurrent resets: %v", err)
		}
	})

	// #244 seed: POST a fixture and read the seeded resource back via the SDK.
	t.Run("admin-seed-loads-fixtures", func(t *testing.T) {
		ctx := context.Background()
		_ = admin.Reset(ctx) // clean slate

		fixture := `{"buckets":[{"name":"seeded-bucket","objects":[{"key":"hello.txt","body":"hi from seed"}]}]}`
		if err := admin.Seed(ctx, fixture); err != nil {
			t.Fatalf("POST /_cloudemu/seed: %v", err)
		}

		client := awsS3(inst)
		obj, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("seeded-bucket"), Key: aws.String("hello.txt")})
		if err != nil {
			t.Fatalf("seeded object not readable via SDK: %v", err)
		}
		body, _ := io.ReadAll(obj.Body)
		if string(body) != "hi from seed" {
			t.Fatalf("seeded object body = %q, want %q", body, "hi from seed")
		}
	})
}

// serveRow is one row of a request-path suite: the subtest
// TestServe<Feature>/<Name>. Each row starts its own instance, so rows share
// no state and a -run pattern starts only the rows it selects. A fixer adds
// its issue rows here with a Gap; the fix removes the Gap.
type serveRow struct {
	Name string             // <cloud>/<service>/<case>, or serve/..., admin/... with Leg set
	Leg  servetest.Leg      // CI leg of a row whose name does not start with a cloud
	Opts []servetest.Option // how the row's instance starts
	Gap  *servetest.Gap     // set while the row fails because of an open issue
	Run  func(t *testing.T, inst *servetest.Instance) error
}

// runServeRows runs every row against its own instance through
// servetest.Expect, so a failure is an error a Gap can match. extra options
// (an image) reach every row's instance.
func runServeRows(t *testing.T, rows []serveRow, extra ...servetest.Option) {
	t.Helper()

	seen := map[string]bool{}

	for _, r := range rows {
		if seen[r.Name] {
			t.Fatalf("row %s is listed twice", r.Name)
		}

		seen[r.Name] = true
	}

	for _, r := range rows {
		t.Run(r.Name, func(t *testing.T) {
			opts := append([]servetest.Option{servetest.WithLeg(rowLeg(t, r.Name, r.Leg))}, r.Opts...)
			inst := servetest.Start(t, append(opts, extra...)...)

			servetest.Expect(t, r.Gap, r.Name, func() error { return r.Run(t, inst) })
		})
	}
}

// rowLeg is the CI leg of a row: the first segment of its name, where oci, k8s
// and openshift run in the other leg, or the leg the row declares.
func rowLeg(t *testing.T, name string, declared servetest.Leg) servetest.Leg {
	t.Helper()

	if declared != "" {
		return declared
	}

	switch first, _, _ := strings.Cut(name, "/"); first {
	case "aws":
		return servetest.LegAWS
	case "azure":
		return servetest.LegAzure
	case "gcp":
		return servetest.LegGCP
	case "oci", "k8s", "openshift":
		return servetest.LegOther
	}

	t.Fatalf("row %s: its name names no cloud, so it declares its CI leg", name)

	return ""
}
