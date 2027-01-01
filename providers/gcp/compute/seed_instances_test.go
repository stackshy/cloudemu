package compute_test

import (
	"maps"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/seedctx"
	"github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/seed"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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
	instances, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), cfg, 3)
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
	instances, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), cfg, 1)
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
	instances, err := provider.RunInstances(seedctx.WithInstanceNames(t.Context()), cfg, 3)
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

func TestSeedBatchNameCollision(t *testing.T) {
	for _, tt := range []struct {
		name      string
		first     driver.InstanceConfig
		firstSize int
		next      driver.InstanceConfig
		nextSize  int
		retryName string
	}{
		{
			name:      "batch after existing native instance",
			first:     nativeSeedConfig("web-2", "us-central1-a"),
			firstSize: 1,
			next:      portableSeedConfig("web"),
			nextSize:  3,
			retryName: "web",
		},
		{
			name:      "native launch after seeded batch",
			first:     portableSeedConfig("web"),
			firstSize: 3,
			next:      nativeSeedConfig("web-2", "us-central1-a"),
			nextSize:  1,
		},
		{
			name:      "overlapping portable batches",
			first:     portableSeedConfig("web"),
			firstSize: 3,
			next:      portableSeedConfig("web-2"),
			nextSize:  2,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			provider := compute.New(config.NewOptions(config.WithProjectID("seed-project")))
			if _, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), tt.first, tt.firstSize); err != nil {
				t.Fatal(err)
			}
			if _, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), tt.next, tt.nextSize); !cerrors.IsAlreadyExists(err) {
				t.Errorf("overlapping launch = %v, want AlreadyExists", err)
			}
			vms, err := provider.DescribeInstances(ctx, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(vms) != tt.firstSize {
				t.Fatalf("found %d VMs, want only the original %d", len(vms), tt.firstSize)
			}
			if tt.retryName != "" {
				if _, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), portableSeedConfig(tt.retryName), 1); err != nil {
					t.Fatalf("rejected batch left %q reserved: %v", tt.retryName, err)
				}
			}
		})
	}
}

func TestSeedNamesScopedToZoneAndProject(t *testing.T) {
	provider := compute.New(config.NewOptions(config.WithProjectID("seed-project")))
	ctx := t.Context()
	if _, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), portableSeedConfig("web"), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), nativeSeedConfig("web", "us-central1-b"), 1); err != nil {
		t.Fatal(err)
	}
	other := scope.WithProject(ctx, "other")
	if _, err := provider.RunInstances(seedctx.WithInstanceNames(other), portableSeedConfig("web"), 1); err != nil {
		t.Fatal(err)
	}
}

func TestSeedFallbackNames(t *testing.T) {
	for _, name := range []string{"", "Web", "my server", strings.Repeat("a", 64)} {
		t.Run(name, func(t *testing.T) {
			provider := compute.New(config.NewOptions(config.WithRegion("europe-west1"), config.WithProjectID("seed-project")))
			ctx := seedctx.WithInstanceNames(t.Context())
			cfg := portableSeedConfig(name)
			if name == "" {
				cfg.Tags = nil
			}
			inputTags := maps.Clone(cfg.Tags)
			names := make(map[string]bool)
			for range 2 {
				instances, err := provider.RunInstances(ctx, cfg, 3)
				if err != nil {
					t.Fatal(err)
				}
				if len(instances) != 3 {
					t.Fatalf("got %d VMs, want 3", len(instances))
				}
				for _, vm := range instances {
					got := vm.Tags[driver.GCPNameTag]
					if err := driver.ValidateGCPResourceName(got); err != nil {
						t.Fatalf("generated invalid name %q: %v", got, err)
					}
					if names[got] {
						t.Fatalf("duplicate seeded instance name %q", got)
					}
					names[got] = true
					if vm.Tags[driver.GCPZoneTag] != "europe-west1-b" || vm.Tags["Name"] != name {
						t.Fatalf("unexpected seeded tags: %v", vm.Tags)
					}
				}
			}
			if !maps.Equal(cfg.Tags, inputTags) {
				t.Fatalf("input tags mutated: %v", cfg.Tags)
			}
		})
	}
}

func portableSeedConfig(name string) driver.InstanceConfig {
	return driver.InstanceConfig{ImageID: "debian-12", InstanceType: "e2-micro", Tags: map[string]string{"Name": name}}
}

func nativeSeedConfig(name, zone string) driver.InstanceConfig {
	return driver.InstanceConfig{ImageID: "debian-12", InstanceType: "e2-micro", Tags: map[string]string{
		driver.GCPNameTag: name, driver.GCPZoneTag: zone,
	}}
}

func TestConcurrentSeedBatches(t *testing.T) {
	provider := compute.New(config.NewOptions(config.WithProjectID("seed-project")))
	ctx := t.Context()
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), portableSeedConfig("web"), 3)
			results <- err
		}()
	}
	close(start)
	succeeded := 0
	for range 2 {
		err := <-results
		if err == nil {
			succeeded++
		} else if !cerrors.IsAlreadyExists(err) {
			t.Fatal(err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("%d successful competing batches, want 1", succeeded)
	}
	vms, err := provider.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(vms) != 3 {
		t.Fatalf("found %d VMs, want 3", len(vms))
	}
}

func TestSeedAndRenameCollision(t *testing.T) {
	provider := compute.New(config.NewOptions(config.WithProjectID("seed-project")))
	ctx := t.Context()
	vms, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), nativeSeedConfig("original", "us-central1-a"), 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.StopInstances(ctx, []string{vms[0].ID}); err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		results <- provider.RenameInstanceGCP(ctx, vms[0].ID, "original", "web")
	}()
	go func() {
		<-start
		_, err := provider.RunInstances(seedctx.WithInstanceNames(ctx), portableSeedConfig("web"), 1)
		results <- err
	}()
	close(start)

	succeeded := 0
	for range 2 {
		err := <-results
		if err == nil {
			succeeded++
		} else if !cerrors.IsAlreadyExists(err) {
			t.Fatal(err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("%d successful competing name writes, want 1", succeeded)
	}
}
