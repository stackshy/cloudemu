package containerinstances

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/containerinstances/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestSnapshotRoundTripContainerInstances proves a snapshot/restore round-trip
// preserves a container group under its composite ARM identity.
func TestSnapshotRoundTripContainerInstances(t *testing.T) {
	ctx := context.Background()
	src := New(config.NewOptions())

	sc := scope.Scope{Subscription: "sub1", ResourceGroup: "rg1"}
	if _, err := src.CreateContainerGroup(ctx, driver.ContainerGroupConfig{
		Name:     "cg1",
		Location: "eastus",
		OSType:   "Linux",
		Containers: []driver.ContainerConfig{
			{Name: "c1", Image: "nginx:latest", Ports: []driver.Port{{Port: 80, Protocol: "TCP"}}},
		},
		Tags:  map[string]string{"env": "prod"},
		Scope: sc,
	}); err != nil {
		t.Fatalf("CreateContainerGroup: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := New(config.NewOptions())
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := dst.GetContainerGroup(ctx, "sub1", "rg1", "cg1")
	if err != nil {
		t.Fatalf("GetContainerGroup: %v", err)
	}

	if got.Name != "cg1" || got.Tags["env"] != "prod" || len(got.Containers) != 1 {
		t.Fatalf("restored group = %+v", got)
	}

	if ports := got.Containers[0].Ports; len(ports) != 1 || ports[0].Port != 80 {
		t.Fatalf("restored container ports = %+v, want [80/TCP]", ports)
	}
}

// TestRestoreOlderKeys loads a state saved when the keys kept the case of the
// request.
func TestRestoreOlderKeys(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	err := m.Restore(ctx, snapshot.Segment{State: []byte(
		`{"groups":{"sub1/RG1/Cg1":{"group":{"Name":"Cg1","Scope":{"Subscription":"sub1","ResourceGroup":"RG1"}}}}}`)})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}

	for _, name := range []string{"Cg1", "cg1"} {
		got, err := m.GetContainerGroup(ctx, "sub1", "RG1", name)
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}

		if got.Name != "Cg1" {
			t.Errorf("get %s = %q, want Cg1", name, got.Name)
		}
	}
}
