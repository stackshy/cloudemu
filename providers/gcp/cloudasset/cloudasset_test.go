package cloudasset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

const testFeed = "projects/p/feeds/a"

var testTime = time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)

func newMock() *Mock {
	return New(config.NewOptions(config.WithProjectID("home"), config.WithClock(config.NewFakeClock(testTime))))
}

func feed(name string) *driver.Feed {
	return &driver.Feed{
		Name: name, AssetTypes: []string{"storage.googleapis.com/Bucket"}, ContentType: "RESOURCE",
		Labels:           map[string]string{"env": "prod"},
		FeedOutputConfig: map[string]any{"pubsubDestination": map[string]any{"topic": "projects/p/topics/t"}},
	}
}

func TestRequiredFields(t *testing.T) {
	m := New(config.NewOptions())

	for what, c := range map[string]*driver.OutputConfig{
		"no output config": nil,
		"no destination":   {},
		"empty gcs":        {GCSDestination: &driver.GCSDestination{}},
		"no table":         {BigQueryDestination: &driver.BigQueryDestination{Dataset: "d"}},
	} {
		if _, err := m.ExportAssets(t.Context(), &driver.ExportRequest{OutputConfig: c}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("export with %s = %v, want InvalidArgument", what, err)
		}
	}

	noTopic, noAssets := feed(testFeed), feed(testFeed)
	noTopic.FeedOutputConfig, noAssets.AssetTypes = nil, nil

	for what, f := range map[string]*driver.Feed{"no topic": noTopic, "no assets": noAssets} {
		if _, err := m.CreateFeed(t.Context(), f); !cerrors.IsInvalidArgument(err) {
			t.Errorf("create with %s = %v, want InvalidArgument", what, err)
		}
	}

	createFeed(t, m, testFeed)

	patch := &driver.FeedPatch{FeedOutputConfig: map[string]any{}}
	if _, err := m.UpdateFeed(t.Context(), testFeed, patch); !cerrors.IsInvalidArgument(err) {
		t.Errorf("patch without a topic = %v, want InvalidArgument", err)
	}

	if f := getFeed(t, m, testFeed); f.FeedOutputConfig["pubsubDestination"] == nil {
		t.Error("the refused patch changed the feed")
	}
}

func createFeed(t *testing.T, m *Mock, name string) *driver.Feed {
	t.Helper()

	f, err := m.CreateFeed(t.Context(), feed(name))
	if err != nil {
		t.Fatal(err)
	}

	return f
}

func getFeed(t *testing.T, m *Mock, name string) *driver.Feed {
	t.Helper()

	f, err := m.GetFeed(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}

	return f
}

func TestFeedLifecycle(t *testing.T) {
	m := newMock()

	created := createFeed(t, m, testFeed)
	createFeed(t, m, "projects/p/feeds/0")
	createFeed(t, m, "projects/p2/feeds/a")

	if _, err := m.CreateFeed(t.Context(), feed(testFeed)); !cerrors.IsAlreadyExists(err) {
		t.Errorf("second create = %v, want AlreadyExists", err)
	}

	// The reply shares no memory with the state.
	created.AssetTypes[0], created.Labels["env"] = "x", "x"
	created.FeedOutputConfig["pubsubDestination"].(map[string]any)["topic"] = "x"

	if got := getFeed(t, m, testFeed); !reflect.DeepEqual(got, feed(testFeed)) {
		t.Errorf("stored feed = %+v, want %+v", got, feed(testFeed))
	}

	feeds, err := m.ListFeeds(t.Context(), "projects/p")
	if err != nil || len(feeds) != 2 || feeds[1].Name != testFeed {
		t.Errorf("feeds of p = %+v, %v; want its two, sorted", feeds, err)
	}

	if err := m.DeleteFeed(t.Context(), testFeed); err != nil {
		t.Fatal(err)
	}

	_, getErr := m.GetFeed(t.Context(), testFeed)
	_, updateErr := m.UpdateFeed(t.Context(), testFeed, &driver.FeedPatch{})

	for call, err := range map[string]error{"get": getErr, "update": updateErr, "delete": m.DeleteFeed(t.Context(), testFeed)} {
		if !cerrors.IsNotFound(err) {
			t.Errorf("%s after delete = %v, want NotFound", call, err)
		}
	}
}

// TestFeedByProjectNumber: a feed is the same one by project number and by
// project ID, and answers with the ID.
func TestFeedByProjectNumber(t *testing.T) {
	m := newMock()
	m.SetProjectNumberResolver(func(number string) (string, bool) { return "p", number == "42" })

	const byNumber = "projects/42/feeds/a"

	if f := createFeed(t, m, byNumber); f.Name != testFeed {
		t.Errorf("created = %s, want %s", f.Name, testFeed)
	}

	if _, err := m.CreateFeed(t.Context(), feed(testFeed)); !cerrors.IsAlreadyExists(err) {
		t.Errorf("create by ID = %v, want AlreadyExists", err)
	}

	if f := getFeed(t, m, byNumber); f.Name != testFeed {
		t.Errorf("get by number = %s, want %s", f.Name, testFeed)
	}

	feeds, err := m.ListFeeds(t.Context(), "projects/42")
	if err != nil || len(feeds) != 1 {
		t.Errorf("list by number = %+v, %v; want the feed", feeds, err)
	}

	if _, err := m.UpdateFeed(t.Context(), byNumber, &driver.FeedPatch{AssetNames: []string{"n"}}); err != nil {
		t.Errorf("update by number: %v", err)
	}

	if err := m.DeleteFeed(t.Context(), byNumber); err != nil {
		t.Errorf("delete by number: %v", err)
	}

	createFeed(t, m, "projects/43/feeds/a")
	createFeed(t, m, "folders/42/feeds/a")

	if f := getFeed(t, m, "folders/42/feeds/a"); f.Name != "folders/42/feeds/a" {
		t.Errorf("folder feed = %s, want its name unchanged", f.Name)
	}
}

func TestUpdateFeedSetsOnlyThePatch(t *testing.T) {
	m := newMock()
	createFeed(t, m, testFeed)

	contentType := "IAM_POLICY"
	names := []string{"//storage.googleapis.com/b"}

	if _, err := m.UpdateFeed(t.Context(), testFeed, &driver.FeedPatch{AssetNames: names, ContentType: &contentType}); err != nil {
		t.Fatal(err)
	}

	names[0] = "x"

	want := feed(testFeed)
	want.AssetNames, want.ContentType = []string{"//storage.googleapis.com/b"}, contentType

	if got := getFeed(t, m, testFeed); !reflect.DeepEqual(got, want) {
		t.Errorf("after the first patch = %+v, want %+v", got, want)
	}

	got, err := m.UpdateFeed(t.Context(), testFeed, &driver.FeedPatch{
		AssetTypes: []string{}, Labels: map[string]string{}, Condition: map[string]any{"title": "t"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(got.AssetTypes)+len(got.Labels) != 0 || got.Condition["title"] != "t" || got.ContentType != contentType {
		t.Errorf("after the second patch = %+v, want the empty fields cleared", got)
	}
}

type fakeInventory struct {
	query resourcediscovery.Query
	err   error
}

func (f *fakeInventory) List(_ context.Context, q resourcediscovery.Query) ([]resourcediscovery.Resource, error) {
	f.query = q

	return []resourcediscovery.Resource{{
		Service: "storage", Type: "bucket", ID: "b", ARN: "projects/p/buckets/b", Region: "us", Tags: map[string]string{"env": "prod"},
	}}, f.err
}

// TestCloudAssetUpdateCopies: the feed an update returns shares nothing with
// the stored one, and a list is scoped to its parent.
func TestCloudAssetUpdateCopies(t *testing.T) {
	m := newMock()
	createFeed(t, m, testFeed)

	contentType := "IAM_POLICY"

	got, err := m.UpdateFeed(t.Context(), testFeed, &driver.FeedPatch{ContentType: &contentType})
	if err != nil {
		t.Fatal(err)
	}

	got.FeedOutputConfig["pubsubDestination"].(map[string]any)["topic"] = "changed"

	want := feed(testFeed)
	want.ContentType = contentType

	if again := getFeed(t, m, testFeed); !reflect.DeepEqual(again, want) {
		t.Errorf("stored feed = %+v, want %+v", again, want)
	}

	for parent, n := range map[string]int{"projects/p": 1, "projects/q": 0} {
		if feeds, err := m.ListFeeds(t.Context(), parent); err != nil || len(feeds) != n {
			t.Errorf("ListFeeds(%s) = %d feeds, %v; want %d", parent, len(feeds), err, n)
		}
	}
}

func TestExportAssets(t *testing.T) {
	m, inv := newMock(), &fakeInventory{}
	req := &driver.ExportRequest{
		Parent:       "projects/p",
		Filter:       driver.AssetFilter{Services: []string{"storage"}, Type: "bucket", Region: "us", Labels: map[string]string{"env": "prod"}},
		OutputConfig: &driver.OutputConfig{GCSDestination: &driver.GCSDestination{URI: "gs://b/o"}},
	}

	if out, err := m.ExportAssets(t.Context(), req); err != nil || len(out.Assets) != 0 {
		t.Errorf("export without an inventory = %+v, %v; want no asset", out, err)
	}

	m.SetInventory(inv)

	out, err := m.ExportAssets(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}

	want := driver.Asset{
		Service: "storage", Type: "bucket", ID: "b", Path: "projects/p/buckets/b", Region: "us", Labels: map[string]string{"env": "prod"},
	}
	if len(out.Assets) != 1 || !reflect.DeepEqual(out.Assets[0], want) || !out.ReadTime.Equal(testTime) || out.OutputConfig != req.OutputConfig {
		t.Errorf("export = %+v, want %+v read at %v", out, want, testTime)
	}

	if q := inv.query; !slices.Equal(q.Services, []string{"storage"}) || q.Type != "bucket" || q.Region != "us" || q.Tags["env"] != "prod" {
		t.Errorf("inventory query = %+v, want the filter", q)
	}

	start, ok := m.exportAssetsOperation(t.Context(), req, out)
	if !ok || !strings.HasPrefix(start.Name, "projects/p/operations/cloudemu-export-") || start.Parent != "projects/p" ||
		start.Service != driver.OperationService {
		t.Errorf("operation = %+v, %v", start, ok)
	}

	var res driver.ExportResult
	if err := json.Unmarshal(start.Result, &res); err != nil || !reflect.DeepEqual(&res, out) {
		t.Errorf("operation result = %+v, %v; want %+v", res, err, out)
	}

	if start, _ := m.exportAssetsOperation(t.Context(), &driver.ExportRequest{}, out); start.Parent != "projects/home" {
		t.Errorf("parent of an export without one = %q, want the provider's project", start.Parent)
	}

	if out, err := m.ExportAssets(t.Context(), &driver.ExportRequest{Filter: driver.AssetFilter{MatchNone: true}, OutputConfig: req.OutputConfig}); err != nil || len(out.Assets) != 0 {
		t.Errorf("export that matches none = %+v, %v", out, err)
	}

	inv.err = errors.New("boom")
	if _, err := m.ExportAssets(t.Context(), req); !errors.Is(err, inv.err) {
		t.Errorf("export over a failing inventory = %v, want its error", err)
	}
}

// TestCloudAssetSnapshot checks that a feed survives a snapshot restored over
// other state with every field.
func TestCloudAssetSnapshot(t *testing.T) {
	src := newMock()
	createFeed(t, src, testFeed)

	data, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newMock()
	createFeed(t, dst, "projects/p/feeds/gone")

	if err := dst.Restore(t.Context(), data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	feeds, err := dst.ListFeeds(t.Context(), "projects/p")
	if err != nil || len(feeds) != 1 || !reflect.DeepEqual(&feeds[0], feed(testFeed)) {
		t.Fatalf("after restore = %+v, %v; want %+v", feeds, err, feed(testFeed))
	}

	if err := dst.Restore(t.Context(), snapshot.Segment{State: []byte(`{`)}); err == nil {
		t.Fatal("restore of a broken section succeeded")
	}
}

func TestConcurrentFeeds(t *testing.T) {
	m := newMock()

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Go(func() {
			name := fmt.Sprintf("projects/p/feeds/%d", i%4)

			for n := range 20 {
				_, _ = m.CreateFeed(t.Context(), feed(name))
				_, _ = m.UpdateFeed(t.Context(), name, &driver.FeedPatch{Labels: map[string]string{"n": fmt.Sprint(n)}})
				_, _ = m.ListFeeds(t.Context(), "projects/p")
				_, _ = snapshottest.Take(t.Context(), m, snapshot.Options{})
				_ = m.DeleteFeed(t.Context(), name)
			}
		})
	}

	wg.Wait()

	if feeds, _ := m.ListFeeds(t.Context(), "projects/p"); len(feeds) != 0 {
		t.Errorf("left = %+v, want none", feeds)
	}
}

func TestCreateFeedWithoutID(t *testing.T) {
	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "feed", Reason: "invalidArgument", Message: "feedId is required", Call: func() error {
			_, err := New(config.NewOptions()).CreateFeed(t.Context(), &driver.Feed{Name: "projects/p/feeds/"})

			return err
		}},
	})
}

func TestFeedDestinationAsStringMap(t *testing.T) {
	m := newMock()
	f := feed(testFeed)
	f.FeedOutputConfig = map[string]any{"pubsubDestination": map[string]string{"topic": "projects/p/topics/t"}}

	if _, err := m.CreateFeed(context.Background(), f); err != nil {
		t.Errorf("create with a string map destination: %v", err)
	}
}
