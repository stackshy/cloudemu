package filestore_test

import (
	"context"
	"net/http/httptest"
	"reflect"
	"testing"

	file "google.golang.org/api/file/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// restoredServer saves p's state, restores it into a fresh provider and
// serves that one, the way a --persist restart does.
func restoredServer(t *testing.T, p *gcpprovider.Provider) *httptest.Server {
	t.Helper()

	ctx := context.Background()

	services, err := p.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	ps, err := persist.Export(ctx, services, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	fresh := cloudemu.NewGCP()
	freshServices, err := fresh.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persist.Restore(ctx, freshServices, &ps); err != nil {
		t.Fatalf("restore: %v", err)
	}

	ts := httptest.NewServer(gcpserver.NewFromProvider(fresh))
	t.Cleanup(ts.Close)

	return ts
}

// TestFilestoreSurvivesProviderRestore drives the real file/v1 client: an
// instance created before a provider snapshot reads back the same, and lists
// in its location, from a server over the restored provider, where
// Memorystore shares the instances path.
func TestFilestoreSurvivesProviderRestore(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc := newFileService(t, ts)

	_, err := svc.Projects.Locations.Instances.Create(parent(), &file.Instance{
		Tier:       "BASIC_HDD",
		FileShares: []*file.FileShareConfig{{Name: "share1", CapacityGb: 1024}},
		Networks:   []*file.NetworkConfig{{Network: "default"}},
	}).InstanceId("kept").Context(ctx).Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	before, err := svc.Projects.Locations.Instances.Get(fsName("kept")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	restored := newFileService(t, restoredServer(t, p))

	after, err := restored.Projects.Locations.Instances.Get(fsName("kept")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	before.ServerResponse, after.ServerResponse = file.Instance{}.ServerResponse, file.Instance{}.ServerResponse
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("after restore = %+v, want %+v", after, before)
	}

	list, err := restored.Projects.Locations.Instances.List(parent()).Context(ctx).Do()
	if err != nil || len(list.Instances) != 1 {
		t.Fatalf("list after restore = %+v, %v; want the instance", list, err)
	}
}
