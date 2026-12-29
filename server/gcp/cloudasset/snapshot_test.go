package cloudasset_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cloudasset "google.golang.org/api/cloudasset/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	rmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

// client serves p and returns the real cloudasset/v1 client for it.
func client(t *testing.T, p *gcp.Provider) *cloudasset.Service {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc, err := cloudasset.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc
}

// restored is a fresh provider with the snapshot of p.
func restored(t *testing.T, p *gcp.Provider) *gcp.Provider {
	t.Helper()

	services, err := p.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	ps, err := persisttest.Save(t.Context(), services, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	fresh := cloudemu.NewGCP(config.WithGCPProjects("demo"))

	freshServices, err := fresh.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(t.Context(), freshServices, ps); err != nil {
		t.Fatal(err)
	}

	return fresh
}

func feedRequest() *cloudasset.CreateFeedRequest {
	return &cloudasset.CreateFeedRequest{FeedId: "kept", Feed: &cloudasset.Feed{
		AssetTypes: []string{"storage.googleapis.com/Bucket"}, ContentType: "RESOURCE",
		FeedOutputConfig: &cloudasset.FeedOutputConfig{
			PubsubDestination: &cloudasset.PubsubDestination{Topic: "projects/demo/topics/t"},
		},
	}}
}

// TestFeedSurvivesProviderRestore: a feed made before a provider snapshot
// reads back the same from a server over the restored provider.
func TestFeedSurvivesProviderRestore(t *testing.T) {
	p := cloudemu.NewGCP(config.WithGCPProjects("demo"))

	created, err := client(t, p).Feeds.Create("projects/demo", feedRequest()).Context(t.Context()).Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := client(t, restored(t, p)).Feeds.Get(created.Name).Context(t.Context()).Do()
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	if got.ContentType != "RESOURCE" || len(got.AssetTypes) != 1 ||
		got.FeedOutputConfig == nil || got.FeedOutputConfig.PubsubDestination.Topic != "projects/demo/topics/t" {
		t.Fatalf("feed after restore = %+v", got)
	}
}

// TestCreateFeedIDInQuery: Terraform sends the id of a new feed as a query
// parameter; a create without an id is refused.
func TestCreateFeedIDInQuery(t *testing.T) {
	svc := client(t, cloudemu.NewGCP(config.WithGCPProjects("demo")))
	req := feedRequest()
	req.FeedId = ""

	f, err := svc.Feeds.Create("projects/demo", req).Context(t.Context()).Do(googleapi.QueryParameter("feedId", "q"))
	if err != nil || f.Name != "projects/demo/feeds/q" {
		t.Errorf("create with the id in the query = %+v, %v; want projects/demo/feeds/q", f, err)
	}

	_, err = svc.Feeds.Create("projects/demo", req).Context(t.Context()).Do()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadRequest {
		t.Errorf("create without an id = %v, want 400", err)
	}
}

// TestFeedByProjectNumber: gcloud creates a feed under the project's ID and
// reads it under the number Resource Manager reports, for the provider's own
// project and for a created one.
func TestFeedByProjectNumber(t *testing.T) {
	p := cloudemu.NewGCP(config.WithGCPProjects("demo"))

	made, err := p.ResourceManager.CreateProject(t.Context(), &rmdriver.CreateProjectInput{ID: "made-project"})
	if err != nil {
		t.Fatal(err)
	}

	svc := client(t, p)

	for id, number := range map[string]string{p.ProjectID: p.ResourceManager.Mock.NumberForID(p.ProjectID), made.ID: made.Number} {
		created, err := svc.Feeds.Create("projects/"+id, feedRequest()).Context(t.Context()).Do()
		if err != nil {
			t.Fatalf("create in %s: %v", id, err)
		}

		got, err := svc.Feeds.Get("projects/" + number + "/feeds/kept").Context(t.Context()).Do()
		if err != nil || got.Name != created.Name {
			t.Errorf("get by number %s = %+v, %v; want %s", number, got, err, created.Name)
		}
	}
}

// TestExportOperationSurvivesProviderRestore: an export operation is polled
// from a server on the restored state, with the assets of the time of the
// export.
func TestExportOperationSurvivesProviderRestore(t *testing.T) {
	p := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	if err := p.GCS.CreateBucket(t.Context(), "exported"); err != nil {
		t.Fatal(err)
	}

	want, err := client(t, p).V1.ExportAssets("projects/demo", &cloudasset.ExportAssetsRequest{
		OutputConfig: &cloudasset.OutputConfig{BigqueryDestination: &cloudasset.BigQueryDestination{
			Dataset: "projects/demo/datasets/d", Table: "t", Force: true, PartitionSpec: &cloudasset.PartitionSpec{PartitionKey: "READ_TIME"},
		}},
	}).Context(t.Context()).Do()
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	if err := p.GCS.DeleteBucket(t.Context(), "exported"); err != nil {
		t.Fatal(err)
	}

	got, err := client(t, restored(t, p)).Operations.Get(want.Name).Context(t.Context()).Do()
	if err != nil {
		t.Fatalf("poll after restore: %v", err)
	}

	if !got.Done || string(got.Response) != string(want.Response) || string(got.Metadata) != string(want.Metadata) {
		t.Errorf("poll after restore = %s %s, want %s %s", got.Response, got.Metadata, want.Response, want.Metadata)
	}

	for _, part := range []string{`"exported"`, `"partitionKey":"READ_TIME"`, `"bigqueryResult":{"dataset":"projects/demo/datasets/d"}`} {
		if !strings.Contains(string(got.Response), part) {
			t.Errorf("response = %s, want %s in it", got.Response, part)
		}
	}
}

// TestChaosReachesCloudAsset: a wire call runs the provider's interceptors: an
// outage of the service fails it, and nothing is written.
func TestChaosReachesCloudAsset(t *testing.T) {
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	svc := client(t, cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithInterceptors(engine)))
	outage := engine.Apply(chaos.ServiceOutage("cloudasset", time.Hour))

	_, createErr := svc.Feeds.Create("projects/demo", feedRequest()).Context(t.Context()).Do()
	_, exportErr := svc.V1.ExportAssets("projects/demo", &cloudasset.ExportAssetsRequest{}).Context(t.Context()).Do()

	for call, err := range map[string]error{"create": createErr, "export": exportErr} {
		var apiErr *googleapi.Error
		if !errors.As(err, &apiErr) || apiErr.Code < http.StatusInternalServerError {
			t.Errorf("%s during an outage: %v, want a server error", call, err)
		}
	}

	outage.Stop()

	list, err := svc.Feeds.List("projects/demo").Context(t.Context()).Do()
	if err != nil || len(list.Feeds) != 0 {
		t.Fatalf("feeds after the outage = %+v, %v; want none", list, err)
	}
}
