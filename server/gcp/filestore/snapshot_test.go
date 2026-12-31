package filestore_test

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	file "google.golang.org/api/file/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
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

	ps, err := persisttest.Save(ctx, services, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	fresh := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	freshServices, err := fresh.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, freshServices, ps); err != nil {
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
	p := cloudemu.NewGCP(config.WithGCPProjects("demo"))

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

// TestFilestoreOperationAfterRestore: the operations of a create, an update
// and a delete are polled from a server on the restored provider as they were
// from the first one, and a delete's response is empty.
func TestFilestoreOperationAfterRestore(t *testing.T) {
	ctx := t.Context()
	p := cloudemu.NewGCP(config.WithGCPProjects("demo"))

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	instances := newFileService(t, ts).Projects.Locations.Instances

	created, err := instances.Create(parent(), &file.Instance{Tier: "BASIC_HDD"}).InstanceId("kept").Context(ctx).Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	updated, err := instances.Patch(fsName("kept"), &file.Instance{Description: "new"}).UpdateMask("description").Context(ctx).Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	deleted, err := instances.Delete(fsName("kept")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("delete: %v", err)
	}

	ops := newFileService(t, restoredServer(t, p)).Projects.Locations.Operations

	for _, tc := range []struct {
		op             *file.Operation
		verb, response string
	}{
		{op: created, verb: "create", response: `"tier":"BASIC_HDD"`},
		{op: updated, verb: "update", response: `"description":"new"`},
		{op: deleted, verb: "delete", response: `google.protobuf.Empty`},
	} {
		got, err := ops.Get(tc.op.Name).Context(ctx).Do()
		if err != nil {
			t.Errorf("%s: poll after restore: %v", tc.verb, err)
			continue
		}

		if !got.Done || string(got.Response) != string(tc.op.Response) || string(got.Metadata) != string(tc.op.Metadata) {
			t.Errorf("%s: after restore = %s %s, want %s %s", tc.verb, got.Response, got.Metadata, tc.op.Response, tc.op.Metadata)
		}

		if !strings.Contains(string(got.Response), tc.response) || !strings.Contains(string(got.Metadata), `"verb":"`+tc.verb+`"`) {
			t.Errorf("%s: operation = %s %s", tc.verb, got.Response, got.Metadata)
		}
	}
}
