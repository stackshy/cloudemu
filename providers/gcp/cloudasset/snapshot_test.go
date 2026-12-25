package cloudasset

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

func testFeed(name string) *Feed {
	return &Feed{
		Name: name, AssetTypes: []string{"storage.googleapis.com/Bucket"}, ContentType: "RESOURCE",
		Labels:     map[string]string{"env": "rt"},
		FeedOutput: map[string]any{"pubsubDestination": map[string]any{"topic": "projects/p/topics/t"}},
	}
}

// TestCloudAssetSnapshot checks that feeds survive a snapshot restored into
// a fresh backend.
func TestCloudAssetSnapshot(t *testing.T) {
	ctx := context.Background()
	src := New()

	created, err := src.CreateFeed(testFeed("projects/p/feeds/a"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := New()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := dst.GetFeed(created.Name)
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	if !reflect.DeepEqual(got, created) {
		t.Fatalf("after restore = %+v, want %+v", got, created)
	}

	if _, err := dst.CreateFeed(testFeed(created.Name)); err == nil {
		t.Fatal("create of a restored feed name succeeded, want already exists")
	}
}

// TestCloudAssetUpdateCopies checks that an update keeps the name and that
// a returned feed is a copy.
func TestCloudAssetUpdateCopies(t *testing.T) {
	m := New()

	if _, err := m.CreateFeed(testFeed("projects/p/feeds/a")); err != nil {
		t.Fatal(err)
	}

	got, err := m.UpdateFeed("projects/p/feeds/a", func(f *Feed) {
		f.Name = "other"
		f.ContentType = "IAM_POLICY"
	})
	if err != nil {
		t.Fatal(err)
	}

	got.FeedOutput["pubsubDestination"].(map[string]any)["topic"] = "changed"

	again, err := m.GetFeed("projects/p/feeds/a")
	if err != nil {
		t.Fatal(err)
	}

	if again.ContentType != "IAM_POLICY" || again.FeedOutput["pubsubDestination"].(map[string]any)["topic"] != "projects/p/topics/t" {
		t.Fatalf("stored feed = %+v", again)
	}

	if len(m.ListFeeds("projects/p")) != 1 || len(m.ListFeeds("projects/q")) != 0 {
		t.Fatal("list is not scoped to the parent")
	}
}
