package compute_test

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/seed"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func TestSeedInstanceLookup(t *testing.T) {
	provider := compute.New(config.NewOptions(config.WithProjectID("seed-project")))
	fixtures, err := seed.Load([]byte(`{"instances":[{"name":"web","imageId":"debian-12","instanceType":"e2-micro"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := seed.Apply(ctx, fixtures, seed.Target{Compute: provider}); err != nil {
		t.Fatal(err)
	}

	const zone = "us-central1-a"
	vm, err := provider.FindInstanceGCP(ctx, "web", zone)
	if err != nil {
		t.Fatal(err)
	}
	if vm.Tags[driver.GCPZoneTag] != zone {
		t.Fatalf("seeded zone = %q, want %q", vm.Tags[driver.GCPZoneTag], zone)
	}
	const path = "projects/seed-project/zones/us-central1-a/instances/web"
	if id, err := provider.ResolveInstance(ctx, path); err != nil || id != vm.ID {
		t.Fatalf("resolve %q = %s, %v; want %s", path, id, err, vm.ID)
	}
	if err := provider.StopInstances(ctx, []string{vm.ID}); err != nil {
		t.Fatal(err)
	}
	if err := provider.RemoveInstance(ctx, vm.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.FindInstanceGCP(ctx, "web", zone); !cerrors.IsNotFound(err) {
		t.Fatalf("lookup after deletion = %v, want NotFound", err)
	}
}

func TestNamedBatchUsesConfiguredZone(t *testing.T) {
	ctx := t.Context()
	provider := compute.New(config.NewOptions(config.WithRegion("europe-west1"), config.WithProjectID("seed-project")))
	cfg := driver.InstanceConfig{ImageID: "debian-12", InstanceType: "e2-micro", Tags: map[string]string{"Name": "web"}}
	instances, err := provider.RunInstances(ctx, cfg, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(instances) != 3 {
		t.Fatalf("created %d instances, want 3", len(instances))
	}
	for i, name := range []string{"web", "web-2", "web-3"} {
		vm, err := provider.FindInstanceGCP(ctx, name, "europe-west1-b")
		if err != nil {
			t.Fatal(err)
		}
		if vm.ID != instances[i].ID || vm.Tags[driver.GCPZoneTag] != "europe-west1-b" {
			t.Fatalf("unexpected named instance: %+v", vm)
		}
	}
	if len(cfg.Tags) != 1 || cfg.Tags["Name"] != "web" {
		t.Fatalf("input tags mutated: %v", cfg.Tags)
	}
}

func TestNativeInstanceTagsPreserved(t *testing.T) {
	provider := compute.New(config.NewOptions(config.WithRegion("us-central1"), config.WithProjectID("seed-project")))
	ctx := t.Context()
	cfg := driver.InstanceConfig{ImageID: "debian-12", Tags: map[string]string{
		"Name": "label", driver.GCPNameTag: "native", driver.GCPZoneTag: "us-west1-b",
	}}
	instances, err := provider.RunInstances(ctx, cfg, 1)
	if err != nil {
		t.Fatal(err)
	}
	tags := instances[0].Tags
	if tags[driver.GCPNameTag] != "native" || tags[driver.GCPZoneTag] != "us-west1-b" || tags["Name"] != "label" {
		t.Fatalf("native instance tags changed: %v", tags)
	}
}

func TestLongNamedBatch(t *testing.T) {
	provider := compute.New(config.NewOptions(config.WithProjectID("seed-project")))
	name := strings.Repeat("a", 61) + "-2"
	cfg := driver.InstanceConfig{ImageID: "debian-12", Tags: map[string]string{"Name": name}}
	instances, err := provider.RunInstances(t.Context(), cfg, 3)
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool)
	for _, vm := range instances {
		got := vm.Tags[driver.GCPNameTag]
		if err := driver.ValidateGCPResourceName(got); err != nil {
			t.Fatal(err)
		}
		if names[got] {
			t.Fatalf("duplicate seeded instance name %q", got)
		}
		names[got] = true
	}
	if !names[name] {
		t.Fatalf("missing original name %q", name)
	}
}
