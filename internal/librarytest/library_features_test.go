package librarytest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	functions "cloud.google.com/go/functions/apiv2"
	"cloud.google.com/go/functions/apiv2/functionspb"
	gcs "cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/metrics"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestLibraryFeatures pins what a Go caller of the library sees from each
// cross-cutting feature with today's API: one user-visible effect each. The
// commits that move the features to config.WithInterceptors rewrite the setup
// and keep each assertion. The in-process rows run each provider behind its
// wire server in httptest and drive it with the cloud's real SDK.
func TestLibraryFeatures(t *testing.T) {
	rows := []struct {
		name string
		run  func(t *testing.T, ctx context.Context)
	}{
		{"library/recording", libRecording},
		{"library/metrics", libMetrics},
		{"library/rate-limit", libRateLimit},
		{"library/inject", libInject},
		{"library/injected-code-survives", libInjectedCodeSurvives},
		{"library/chaos", libChaos},
		{"library/latency-portable", libLatencyPortable},
		{"library/long-running-method", libLongRunningMethod},
		{"library/every-provider", libEveryProvider},
		{"library/chaos-not-propagated", libChaosNotPropagated},
		{"library/in-process-aws", libInProcessAWS},
		{"library/in-process-azure", libInProcessAzure},
		{"library/in-process-gcp", libInProcessGCP},
		{"library/in-process-oci", libInProcessOCI},
		{"library/interceptor-sees-sdk-call", libInterceptorSeesSDKCall},
		{"library/recorder-and-inject-on-provider", libRecorderAndInjectOnProvider},
		{"gcp/cloudfunctions/gen2-provider-clock", libGen2ProviderClock},
	}

	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) { r.run(t, t.Context()) })
	}
}

// libRecording is LIB-1: a call to a provider with a recorder is recorded.
func libRecording(t *testing.T, ctx context.Context) {
	rec := recorder.New(config.RealClock{})
	b := cloudemu.NewAWS(config.WithInterceptors(rec)).S3

	if err := b.CreateBucket(ctx, "lib-recording"); err != nil {
		t.Fatal(err)
	}

	if n := rec.CallCountFor("storage", "CreateBucket"); n != 1 {
		t.Fatalf("recorded CreateBucket calls = %d, want 1", n)
	}
}

// libMetrics is LIB-2: a call to a provider with a collector is counted.
func libMetrics(t *testing.T, ctx context.Context) {
	mc := metrics.NewCollector(config.RealClock{})
	b := cloudemu.NewAWS(config.WithInterceptors(mc)).S3

	if err := b.CreateBucket(ctx, "lib-metrics"); err != nil {
		t.Fatal(err)
	}

	for _, m := range mc.All() {
		if m.Name == "calls_total" && m.Labels["operation"] == "CreateBucket" && m.Value == 1 {
			return
		}
	}

	t.Fatalf("no calls_total of 1 for CreateBucket in %+v", mc.All())
}

// libRateLimit is LIB-3: past the burst, with no time passing, a call is
// Throttled.
func libRateLimit(t *testing.T, ctx context.Context) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	b := cloudemu.NewAWS(config.WithClock(clock), config.WithInterceptors(ratelimit.New(1, 2, clock))).S3

	for _, name := range []string{"lib-rate-1", "lib-rate-2"} {
		if err := b.CreateBucket(ctx, name); err != nil {
			t.Fatalf("call within the burst: %v", err)
		}
	}

	if err := b.CreateBucket(ctx, "lib-rate-3"); !cerrors.IsThrottled(err) {
		t.Fatalf("call past the burst: %v, want Throttled", err)
	}
}

// libInject is LIB-4: an injected error is what the caller gets.
func libInject(t *testing.T, ctx context.Context) {
	injected := cerrors.New(cerrors.Unavailable, "injected outage")
	inj := inject.NewInjector()
	inj.Set(inject.Rule{Service: "storage", Operation: "CreateBucket"}, injected, inject.Always{})

	b := cloudemu.NewAWS(config.WithInterceptors(inj)).S3

	if err := b.CreateBucket(ctx, "lib-inject"); !errors.Is(err, injected) {
		t.Fatalf("CreateBucket: %v, want the injected error", err)
	}
}

// libInjectedCodeSurvives: an error code injected into a provider is the code
// a Go caller reads back, on a cloud whose wire codec maps it too.
func libInjectedCodeSurvives(t *testing.T, ctx context.Context) {
	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "vnet"}, cerrors.New(cerrors.Unavailable, "injected outage"), inject.Always{})

	_, err := cloudemu.NewAzure(config.WithInterceptors(inj)).VNet.DescribeVPCs(ctx, nil)
	if code := cerrors.GetCode(err); code != cerrors.Unavailable {
		t.Fatalf("DescribeVPCs: %v with code %s, want Unavailable", err, code)
	}
}

// libChaos is LIB-5: during a storage outage a provider with the chaos engine
// in its chain returns the chaos fault.
func libChaos(t *testing.T, ctx context.Context) {
	engine := chaos.New(config.RealClock{})
	defer engine.Stop()

	engine.Apply(chaos.ServiceOutage("storage", time.Minute))

	b := cloudemu.NewAWS(config.WithInterceptors(engine)).S3

	if err := b.CreateBucket(ctx, "lib-chaos"); err == nil {
		t.Fatal("CreateBucket during the outage succeeded")
	}
}

// errNoDelay is a library call that was not delayed by config.WithLatency.
var errNoDelay = errors.New("no delay")

// libLatencyPortable is LIB-6: config.WithLatency delays each call by at
// least the latency.
func libLatencyPortable(t *testing.T, ctx context.Context) {
	const latency = 50 * time.Millisecond

	servetest.Expect(t, nil, "library/latency-portable", func() error {
		b := cloudemu.NewAWS(config.WithLatency(latency)).S3
		start := time.Now()

		if err := b.CreateBucket(ctx, "lib-latency"); err != nil {
			return err
		}

		if d := time.Since(start); d < latency {
			return fmt.Errorf("%w: CreateBucket took %v, want >= %v", errNoDelay, d, latency)
		}

		return nil
	})
}

// libLongRunningMethod is LIB-7: a Cloud SQL insert, which the wire server
// answers as an operation, returns the instance directly to a Go caller.
func libLongRunningMethod(t *testing.T, ctx context.Context) {
	gcp := cloudemu.NewGCP()

	inst, err := gcp.CloudSQL.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "lib-sql", Engine: "POSTGRES_15", InstanceClass: "db-f1-micro",
	})
	if err != nil {
		t.Fatal(err)
	}

	if inst.ID != "lib-sql" {
		t.Fatalf("CreateInstance returned %q", inst.ID)
	}

	got, err := gcp.CloudSQL.DescribeInstances(ctx, []string{"lib-sql"})
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 || got[0].ID != "lib-sql" || got[0].State != inst.State {
		t.Fatalf("DescribeInstances = %+v, want lib-sql in %q", got, inst.State)
	}
}

// libEveryProvider is LIB-8: every provider constructor gives a working
// typed API: one create and one read of a bucket each.
func libEveryProvider(t *testing.T, ctx context.Context) {
	buckets := map[string]storagedriver.Bucket{
		"aws":   cloudemu.NewAWS().S3,
		"azure": cloudemu.NewAzure().BlobStorage,
		"gcp":   cloudemu.NewGCP().GCS,
		"oci":   cloudemu.NewOCI().ObjectStorage,
	}

	for name, b := range buckets {
		if err := b.CreateBucket(ctx, "lib-every-"+name); err != nil {
			t.Fatalf("%s CreateBucket: %v", name, err)
		}

		list, err := b.ListBuckets(ctx)
		if err != nil {
			t.Fatalf("%s ListBuckets: %v", name, err)
		}

		if !slices.ContainsFunc(list, func(i storagedriver.BucketInfo) bool { return i.Name == "lib-every-"+name }) {
			t.Fatalf("%s ListBuckets = %+v, missing lib-every-%s", name, list, name)
		}
	}
}

// libChaosNotPropagated is LIB-9: chaos and injection set on CloudWatch only
// do not reach EC2. RunInstances succeeds and its auto-metrics reach
// CloudWatch's store through the provider wiring, while the caller's own
// CloudWatch calls get the fault.
func libChaosNotPropagated(t *testing.T, ctx context.Context) {
	engine := chaos.New(config.RealClock{})
	defer engine.Stop()

	inj := inject.NewInjector()

	p := cloudemu.NewAWS(config.WithInterceptors(engine, inj))
	outage := engine.Apply(chaos.ServiceOutage("monitoring", time.Minute))
	injected := cerrors.New(cerrors.Unavailable, "injected")
	inj.Set(inject.Rule{Service: "monitoring"}, injected, inject.Always{})

	if _, err := p.CloudWatch.ListMetrics(ctx, "AWS/EC2"); err == nil {
		t.Fatal("ListMetrics succeeded during the monitoring outage")
	}

	if _, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "ami-test", InstanceType: "t2.micro"}, 1); err != nil {
		t.Fatalf("RunInstances with faults on CloudWatch only: %v", err)
	}

	outage.Stop()

	if _, err := p.CloudWatch.ListMetrics(ctx, "AWS/EC2"); !errors.Is(err, injected) {
		t.Fatalf("ListMetrics with the rule set: %v, want the injected error", err)
	}

	inj.Reset()

	names, err := p.CloudWatch.ListMetrics(ctx, "AWS/EC2")
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(names, "CPUUtilization") {
		t.Fatalf("CloudWatch metrics after RunInstances = %v, want the EC2 auto-metrics", names)
	}
}

// The in-process rows write one object through a provider's wire server in
// httptest with the cloud's real SDK and read it back.
const (
	inProcessBucket = "lib-in-process"
	inProcessKey    = "greeting.txt"
	inProcessBody   = "written through the in-process wire server"
	inProcessGCP    = "lib-in-process-project"
)

// wantInProcessBody reads r whole and fails unless it holds inProcessBody.
func wantInProcessBody(t *testing.T, cloud string, r io.Reader) {
	t.Helper()

	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("%s read body: %v", cloud, err)
	}

	if string(got) != inProcessBody {
		t.Fatalf("%s read back %q, want %q", cloud, got, inProcessBody)
	}
}

// libInProcessAWS: NewAWS behind awsserver.NewFromProvider; aws-sdk-go-v2
// PutObject then GetObject returns the bytes.
func libInProcessAWS(t *testing.T, ctx context.Context) { roundTripS3(t, ctx) }

func roundTripS3(t *testing.T, ctx context.Context, opts ...config.Option) {
	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS(opts...)))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	cfg.HTTPClient = ts.Client()
	c := s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = true })

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(inProcessBucket)}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if _, err := c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(inProcessBucket), Key: aws.String(inProcessKey), Body: bytes.NewReader([]byte(inProcessBody)),
	}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	out, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(inProcessBucket), Key: aws.String(inProcessKey)})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	defer out.Body.Close()

	wantInProcessBody(t, "aws", out.Body)
}

// libInProcessAzure: NewAzure behind azureserver.NewFromProvider; azblob
// upload then download returns the bytes.
func libInProcessAzure(t *testing.T, ctx context.Context) { roundTripBlob(t, ctx) }

func roundTripBlob(t *testing.T, ctx context.Context, opts ...config.Option) {
	ts := httptest.NewServer(azureserver.NewFromProvider(cloudemu.NewAzure(opts...)))
	t.Cleanup(ts.Close)

	clientOpts := &azblob.ClientOptions{ClientOptions: sdkconfig.AzureClientOptions(ts.URL, ts.Client()).ClientOptions}

	c, err := azblob.NewClientWithNoCredential(ts.URL+"/", clientOpts)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.CreateContainer(ctx, inProcessBucket, nil); err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}

	if _, err := c.UploadBuffer(ctx, inProcessBucket, inProcessKey, []byte(inProcessBody), nil); err != nil {
		t.Fatalf("UploadBuffer: %v", err)
	}

	resp, err := c.DownloadStream(ctx, inProcessBucket, inProcessKey, nil)
	if err != nil {
		t.Fatalf("DownloadStream: %v", err)
	}
	defer resp.Body.Close()

	wantInProcessBody(t, "azure", resp.Body)
}

// libInProcessGCP: NewGCP behind gcpserver.NewFromProvider; the GCS client
// writes an object to a bucket in an existing project and reads it back.
func libInProcessGCP(t *testing.T, ctx context.Context) { roundTripGCS(t, ctx) }

func roundTripGCS(t *testing.T, ctx context.Context, opts ...config.Option) {
	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(opts...)))
	t.Cleanup(ts.Close)

	if err := sdkconfig.EnsureGCPProject(ctx, sdkconfig.GCP(ts.URL+"/", ts.Client(), ""), inProcessGCP); err != nil {
		t.Fatal(err)
	}

	c, err := gcs.NewClient(ctx, sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })
	c.SetRetry(gcs.WithPolicy(gcs.RetryNever))

	bkt := c.Bucket(inProcessBucket)
	if err := bkt.Create(ctx, inProcessGCP, nil); err != nil {
		t.Fatalf("bucket Create: %v", err)
	}

	w := bkt.Object(inProcessKey).NewWriter(ctx)
	if _, err := w.Write([]byte(inProcessBody)); err != nil {
		t.Fatalf("object Write: %v", err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("object writer Close: %v", err)
	}

	r, err := bkt.Object(inProcessKey).NewReader(ctx)
	if err != nil {
		t.Fatalf("object NewReader: %v", err)
	}
	defer r.Close()

	wantInProcessBody(t, "gcp", r)
}

// libInProcessOCI: NewOCI behind ociserver.New(ociserver.DriversFrom(p));
// oci-go-sdk PutObject then GetObject returns the bytes.
func libInProcessOCI(t *testing.T, ctx context.Context) { roundTripObjectStorage(t, ctx) }

func roundTripObjectStorage(t *testing.T, ctx context.Context, opts ...config.Option) {
	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(cloudemu.NewOCI(opts...))))
	t.Cleanup(ts.Close)

	cfg, err := sdkconfig.OCI()
	if err != nil {
		t.Fatal(err)
	}

	c, err := objectstorage.NewObjectStorageClientWithConfigurationProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}

	c.Host = ts.URL
	c.HTTPClient = ts.Client()

	noRetry := common.NoRetryPolicy()
	md := common.RequestMetadata{RetryPolicy: &noRetry}

	ns, err := c.GetNamespace(ctx, objectstorage.GetNamespaceRequest{RequestMetadata: md})
	if err != nil {
		t.Fatalf("GetNamespace: %v", err)
	}

	if _, err := c.CreateBucket(ctx, objectstorage.CreateBucketRequest{
		NamespaceName: ns.Value,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: common.String(inProcessBucket), CompartmentId: common.String(config.DefaultTenancyOCID),
		},
		RequestMetadata: md,
	}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if _, err := c.PutObject(ctx, objectstorage.PutObjectRequest{
		NamespaceName: ns.Value, BucketName: common.String(inProcessBucket), ObjectName: common.String(inProcessKey),
		ContentLength:   common.Int64(int64(len(inProcessBody))),
		PutObjectBody:   io.NopCloser(bytes.NewReader([]byte(inProcessBody))),
		RequestMetadata: md,
	}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	out, err := c.GetObject(ctx, objectstorage.GetObjectRequest{
		NamespaceName: ns.Value, BucketName: common.String(inProcessBucket), ObjectName: common.String(inProcessKey),
		RequestMetadata: md,
	})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	defer out.Content.Close()

	wantInProcessBody(t, "oci", out.Content)
}

// callSpy records the cloud and operation of every call it sees and lets the
// call through.
type callSpy struct {
	mu    sync.Mutex
	calls []config.Call
}

func (s *callSpy) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	s.mu.Lock()
	s.calls = append(s.calls, config.Call{Op: c.Op, Cloud: c.Cloud})
	s.mu.Unlock()

	return next(ctx)
}

func (s *callSpy) count(cloud string, op config.Op) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := 0

	for _, c := range s.calls {
		if c.Cloud == cloud && c.Op == op {
			n++
		}
	}

	return n
}

func (s *callSpy) operations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]string, 0, len(s.calls))
	for _, c := range s.calls {
		out = append(out, c.Native+"."+c.Operation)
	}

	return out
}

// libInterceptorSeesSDKCall is C05: an interceptor set with
// config.WithInterceptors on a library provider sees the upload a real SDK
// sends through the wire server, once, labeled with the cloud, the storage
// capability, the native service and the provider method the upload handler
// calls.
func libInterceptorSeesSDKCall(t *testing.T, ctx context.Context) {
	rows := []struct {
		cloud, native, op string
		roundTrip         func(t *testing.T, ctx context.Context, opts ...config.Option)
	}{
		{"aws", "s3", "PutObject", roundTripS3},
		{"azure", "blobstorage", "PutBlockBlob", roundTripBlob},
		{"gcp", "gcs", "PutObjectGCS", roundTripGCS},
		{"oci", "objectstorage", "PutObjectWith", roundTripObjectStorage},
	}

	for _, r := range rows {
		t.Run(r.cloud, func(t *testing.T) {
			spy := &callSpy{}
			r.roundTrip(t, ctx, config.WithInterceptors(spy))

			want := config.Op{Service: "storage", Native: r.native, Operation: r.op, CanFail: true}
			if n := spy.count(r.cloud, want); n != 1 {
				t.Fatalf("interceptor saw %+v on %s %d times, want 1; it saw %v", want, r.cloud, n, spy.operations())
			}
		})
	}
}

// libRecorderAndInjectOnProvider is the other half of C05: with a recorder and
// an injector on one provider, in either order, a real SDK gets the injected
// error, the recorder holds that call with it, and the next call goes through.
func libRecorderAndInjectOnProvider(t *testing.T, ctx context.Context) {
	for _, order := range []string{"recorder-first", "inject-first"} {
		t.Run(order, func(t *testing.T) {
			rec := recorder.New(config.RealClock{})
			inj := inject.NewInjector()
			injected := cerrors.New(cerrors.Unavailable, "injected outage")

			chain := []config.Interceptor{rec, inj}
			if order == "inject-first" {
				slices.Reverse(chain)
			}

			inj.Set(inject.Rule{Cloud: "aws", Native: "s3", Operation: "CreateBucketWithOptions"}, injected, inject.NewCountdown(1))

			ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS(config.WithInterceptors(chain...))))
			defer ts.Close()

			cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
			cfg.HTTPClient = ts.Client()
			c := s3.NewFromConfig(cfg, func(o *s3.Options) {
				o.UsePathStyle = true
				o.RetryMaxAttempts = 1
			})
			in := &s3.CreateBucketInput{Bucket: aws.String(inProcessBucket)}

			if _, err := c.CreateBucket(ctx, in); err == nil {
				t.Fatal("CreateBucket with an error injected succeeded")
			}

			if _, err := c.CreateBucket(ctx, in); err != nil {
				t.Fatalf("CreateBucket after the injected error: %v", err)
			}

			calls := rec.CallsFor("storage", "CreateBucketWithOptions")
			if len(calls) != 2 || !errors.Is(calls[0].Error, injected) || calls[1].Error != nil {
				t.Fatalf("recorded CreateBucketWithOptions calls = %+v, want the injected error, then a success", calls)
			}
		})
	}
}

// libGen2ProviderClock: the times of a 2nd gen function and of its operation
// come from the clock of the provider.
func libGen2ProviderClock(t *testing.T, ctx context.Context) {
	const (
		parent = "projects/p/locations/us-central1"
		want   = "2030-01-02T03:04:05Z"
	)

	at, err := time.Parse(time.RFC3339, want)
	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(config.WithGCPProjects("p"), config.WithClock(config.NewFakeClock(at)))))
	t.Cleanup(ts.Close)

	c, err := functions.NewFunctionRESTClient(ctx, sdkconfig.GCP(ts.URL, ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	servetest.Expect(t, nil, "gen2 function times", func() error {
		op, err := c.CreateFunction(ctx, &functionspb.CreateFunctionRequest{
			Parent: parent, FunctionId: "clock",
			Function: &functionspb.Function{BuildConfig: &functionspb.BuildConfig{Runtime: "go126", EntryPoint: "F",
				Source: &functionspb.Source{Source: &functionspb.Source_RepoSource{RepoSource: &functionspb.RepoSource{RepoName: "r"}}}}},
		})
		if err != nil {
			return err
		}

		if _, err = op.Wait(ctx); err != nil {
			return err
		}

		meta, err := op.Metadata()
		if err != nil {
			return err
		}

		fn, err := c.GetFunction(ctx, &functionspb.GetFunctionRequest{Name: parent + "/functions/clock"})
		if err != nil {
			return err
		}

		for _, got := range []struct {
			field string
			at    time.Time
		}{
			{"updateTime", fn.GetUpdateTime().AsTime()},
			{"createTime", fn.GetCreateTime().AsTime()},
			{"operation createTime", meta.GetCreateTime().AsTime()},
		} {
			if !got.at.Equal(at) {
				return fmt.Errorf("%s %s, want %s", got.field, got.at.Format(time.RFC3339), want)
			}
		}

		return nil
	})
}
