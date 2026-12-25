package cloudasset_test

import (
	"context"
	"net/http/httptest"
	"testing"

	cloudasset "google.golang.org/api/cloudasset/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestFeedSurvivesProviderRestore drives the real cloudasset/v1 client: a
// feed made before a provider snapshot reads back the same from a server
// over the restored provider.
func TestFeedSurvivesProviderRestore(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc, err := cloudasset.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	created, err := svc.Feeds.Create("projects/demo", &cloudasset.CreateFeedRequest{FeedId: "kept", Feed: &cloudasset.Feed{
		AssetTypes: []string{"storage.googleapis.com/Bucket"}, ContentType: "RESOURCE",
		FeedOutputConfig: &cloudasset.FeedOutputConfig{
			PubsubDestination: &cloudasset.PubsubDestination{Topic: "projects/demo/topics/t"},
		},
	}}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	services, err := p.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	ps, err := persist.Export(ctx, services, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	fresh := cloudemu.NewGCP()
	freshServices, err := fresh.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persist.Restore(ctx, freshServices, &ps); err != nil {
		t.Fatal(err)
	}

	rts := httptest.NewServer(gcpserver.NewFromProvider(fresh))
	t.Cleanup(rts.Close)

	rsvc, err := cloudasset.NewService(ctx, option.WithEndpoint(rts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	got, err := rsvc.Feeds.Get(created.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	if got.ContentType != "RESOURCE" || len(got.AssetTypes) != 1 ||
		got.FeedOutputConfig == nil || got.FeedOutputConfig.PubsubDestination.Topic != "projects/demo/topics/t" {
		t.Fatalf("feed after restore = %+v", got)
	}
}
