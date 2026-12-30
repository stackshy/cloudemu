package serverkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
)

type awsClients struct {
	s3  *s3.Client
	sqs *sqs.Client
}

func awsClientsFor(url string) awsClients {
	cfg := sdkconfig.AWS(url, "us-east-1", "test", "test", "")

	return awsClients{s3: s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = true }), sqs: sqs.NewFromConfig(cfg)}
}

// export returns GET /_cloudemu/snapshot of srv.
func export(ctx context.Context, srv *httptest.Server) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/_cloudemu/snapshot", http.NoBody)
	if err != nil {
		return nil, err
	}

	resp, err := srv.Client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err == nil && resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("export = %d %s", resp.StatusCode, b)
	}

	return b, err
}

// bundleOf is the snapshot of app that GET /_cloudemu/snapshot sends.
func bundleOf(app *App) ([]byte, error) {
	write, err := app.snapshot(context.Background(), "")
	if err != nil {
		return nil, err
	}

	var b bytes.Buffer
	err = write(&b)

	return b.Bytes(), err
}

// emptyBundle is a bundle without a provider.
func emptyBundle(t *testing.T) []byte {
	t.Helper()

	return bundled(t, &persist.Capture{})
}

// bundled is state as a bundle.
func bundled(t *testing.T, state *persist.Capture) []byte {
	t.Helper()

	b, err := persisttest.Bundle(t.Context(), state)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

// mustExport is export decoded.
func mustExport(t *testing.T, srv *httptest.Server) *persist.Capture {
	t.Helper()

	b, err := export(t.Context(), srv)
	if err != nil {
		t.Fatal(err)
	}

	state, err := persist.ReadBundle(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}

	return state
}

// refuseRestore posts state to srv and wants a 400 that names every one of
// names in its failures.
func refuseRestore(t *testing.T, srv *httptest.Server, state *persist.Capture, names ...string) {
	t.Helper()

	code, answer := postAdmin(t, srv, "snapshot", bundled(t, state))

	var refused struct {
		Failures []string `json:"failures"`
	}
	if err := json.Unmarshal([]byte(answer), &refused); err != nil {
		t.Fatal(err)
	}

	if code != http.StatusBadRequest || len(refused.Failures) != len(names) {
		t.Fatalf("restore = %d %s, want 400 with %d failures", code, answer, len(names))
	}

	for i, name := range names {
		if !strings.HasPrefix(refused.Failures[i], name) {
			t.Errorf("failure %d = %q, want it to start with %q", i, refused.Failures[i], name)
		}
	}
}

func newRestoreServer(t *testing.T, cfg *Config) (*App, *httptest.Server) {
	t.Helper()

	cfg.Host, cfg.Admin = "127.0.0.1", true
	cfg.Ports = map[string]string{"aws": "0", "azure": "0", "gcp": "0"}
	app := newTestApp(t, *cfg)

	srv := httptest.NewServer(app.handlerFor(app.backends["aws"], app.seedFor("aws")))
	t.Cleanup(srv.Close)

	return app, srv
}

// TestAdminRestoreBadBundleKeepsState: one corrupt service in a bundle that
// lacks the live queue answers 400, and the live bucket and queue stay.
func TestAdminRestoreBadBundleKeepsState(t *testing.T) {
	ctx := t.Context()
	_, srv := newRestoreServer(t, &Config{Providers: []string{"aws"}})
	c := awsClientsFor(srv.URL)

	bad := mustExport(t, srv)
	bad.Providers["aws@us-east-1"]["sqs"] = json.RawMessage(`"corrupt"`)

	if _, err := c.s3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("live")}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.sqs.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("live")}); err != nil {
		t.Fatal(err)
	}

	refuseRestore(t, srv, bad, "aws@us-east-1/sqs: ")

	if _, err := c.s3.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String("live")}); err != nil {
		t.Errorf("bucket after a refused restore: %v", err)
	}

	if _, err := c.sqs.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String("live")}); err != nil {
		t.Errorf("queue after a refused restore: %v", err)
	}
}

// TestRestoreFailsOnUnknownService: every service and provider this server
// cannot load is listed, in the order of their keys.
func TestRestoreFailsOnUnknownService(t *testing.T) {
	_, srv := newRestoreServer(t, &Config{Providers: []string{"aws"}})

	snap := mustExport(t, srv)
	snap.Providers["aws"]["ghost"] = json.RawMessage(`{}`)
	snap.Providers["aws@us-east-1"]["s3renamed"] = json.RawMessage(`{}`)
	snap.Providers["other"] = persist.Segments{}

	refuseRestore(t, srv, snap, "aws/ghost: ", "aws@us-east-1/s3renamed: ", "other: ")
}

// TestRestoreStoppedProviders: a section of a provider that does not run loads
// when it is as empty as a fresh provider, and fails naming its services when
// it holds a resource. The Kubernetes data plane counts as one.
func TestRestoreStoppedProviders(t *testing.T) {
	all, src := newRestoreServer(t, &Config{Providers: []string{"aws", "azure", "gcp"}, K8sPort: "0"})
	_, onlyAWS := newRestoreServer(t, &Config{Providers: []string{"aws"}})
	_, onlyGCP := newGCPServer(t)

	empty, err := export(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}

	for name, srv := range map[string]*httptest.Server{"aws": onlyAWS, "gcp": onlyGCP} {
		if code, body := postAdmin(t, srv, "snapshot", empty); code != http.StatusOK {
			t.Fatalf("restore of an empty bundle into %s = %d %s, want 200", name, code, body)
		}
	}

	ctx := t.Context()
	if err := errors.Join(
		all.backend("aws").Seed.Storage.CreateBucket(ctx, "aaa"),
		all.backend("azure").Seed.Storage.CreateBucket(ctx, "zzz"),
		all.backend("gcp").Seed.Storage.CreateBucket(ctx, "ggg"),
	); err != nil {
		t.Fatal(err)
	}

	full := mustExport(t, src)
	full.Providers[backendK8s] = persist.Segments{backendK8s: json.RawMessage(`{"clusters":{"c-1":{}}}`)}

	refuseRestore(t, onlyAWS, full, "azure: not running", "gcp: not running", "kubernetes: not running")
	refuseRestore(t, onlyGCP, full, "aws@us-east-1: not running", "azure: not running", "kubernetes: not running")
}

func newGCPServer(t *testing.T) (*App, *httptest.Server) {
	t.Helper()

	app := newTestApp(t, Config{Providers: []string{"gcp"}, Host: "127.0.0.1", Ports: map[string]string{"gcp": "0"}, Admin: true})
	srv := httptest.NewServer(app.handlerFor(app.backends["gcp"], nil))
	t.Cleanup(srv.Close)

	return app, srv
}

const (
	trafficWriters  = 16
	trafficRestores = 50
)

// TestRestoreInstallDuringTrafficRace: S3 and SQS writers and the on-request
// flusher run while a client restores the last export again and again. No
// request fails, and every export and the state file load again.
func TestRestoreInstallDuringTrafficRace(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "state.json")
	app, srv := newRestoreServer(t, &Config{
		Providers: []string{"aws"}, Persist: true, StateFile: stateFile, PersistStrategy: StrategyOnRequest, Quiet: true,
	})
	app.flusher.Start()

	c := awsClientsFor(srv.URL)

	ctx, stop := context.WithCancel(t.Context())
	defer stop()

	var wg sync.WaitGroup
	for i := range trafficWriters {
		wg.Go(func() {
			for n := 0; ctx.Err() == nil; n++ {
				if err := writeOnce(t.Context(), c, fmt.Sprintf("w%d-%d", i, n)); err != nil {
					t.Errorf("writer %d: %v", i, err)

					return
				}
			}
		})
	}

	for i := range trafficRestores {
		b, err := export(ctx, srv)
		if err != nil {
			t.Fatal(err)
		}

		if code, body := postAdmin(t, srv, "snapshot", b); code != http.StatusOK {
			t.Fatalf("restore %d = %d %s", i, code, body)
		}
	}

	stop()
	wg.Wait()

	if err := errors.Join(app.flusher.Stop(t.Context()), app.state.Close()); err != nil {
		t.Fatal(err)
	}

	if _, err := New(persistConfig(stateFile)); err != nil {
		t.Fatalf("start on the saved state: %v", err)
	}
}

// writeOnce creates a bucket and a queue named name.
func writeOnce(ctx context.Context, c awsClients, name string) error {
	if _, err := c.s3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(name)}); err != nil {
		return err
	}

	_, err := c.sqs.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(name)})

	return err
}

// TestRestoreRejectsOrphanInProcess: a bundle that holds an Event Grid topic but
// not its resource group is refused with both names, and what runs stays.
func TestRestoreRejectsOrphanInProcess(t *testing.T) {
	const (
		sub          = "00000000-0000-0000-0000-000000000000"
		group, topic = "orphan-rg", "orphan-topic"
	)

	ctx := t.Context()
	app := newTestApp(t, Config{Providers: []string{"azure"}, Host: "127.0.0.1", Ports: map[string]string{"azure": "0"}, Admin: true,
		AzureSubscriptions: []string{sub}})
	srv := httptest.NewTLSServer(app.handlerFor(app.backends["azure"], nil))
	t.Cleanup(srv.Close)

	opts := sdkconfig.AzureClientOptions(srv.URL, srv.Client())

	groups, err := armresources.NewResourceGroupsClient(sub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := groups.CreateOrUpdate(ctx, group, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}

	topics, err := armeventgrid.NewTopicsClient(sub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	p, err := topics.BeginCreateOrUpdate(ctx, group, topic, armeventgrid.Topic{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	state := mustExport(t, srv)
	if code, answer := postAdmin(t, srv, "snapshot", bundled(t, state)); code != http.StatusOK {
		t.Fatalf("restore of the untouched export = %d %s", code, answer)
	}

	state.Providers["azure"]["resourcegroups"] = json.RawMessage(`{}`)

	code, answer := postAdmin(t, srv, "snapshot", bundled(t, state))
	if code != http.StatusBadRequest || !strings.Contains(answer, group) || !strings.Contains(answer, topic) {
		t.Fatalf("restore without the group = %d %s, want 400 naming both", code, answer)
	}

	if _, err := topics.Get(ctx, group, topic, nil); err != nil {
		t.Errorf("the running topic after a refused restore: %v", err)
	}
}
