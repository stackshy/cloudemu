package compute_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	gce "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	"github.com/stackshy/cloudemu/v2/seed"
	compute "github.com/stackshy/cloudemu/v2/server/gcp/compute"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

type seedVM struct {
	Name     string `json:"name"`
	Zone     string `json:"zone"`
	SelfLink string `json:"selfLink"`
	Status   string `json:"status"`
}

func TestSeedInstancesByName(t *testing.T) {
	const named = `{"instances":[{"name":"web","imageId":"debian-12","instanceType":"e2-micro","count":3}]}`
	const unnamed = `{"instances":[{"imageId":"debian-12"}]}`
	const invalid = `{"instances":[{"name":"Web","imageId":"debian-12"}]}`
	web := []string{"web", "web-2", "web-3"}
	for _, tt := range []struct {
		name, region, zone, fixture string
		count                       int
		wantNames                   []string
	}{
		{"named", config.DefaultRegion, "us-central1-a", named, 3, web},
		{"named", "europe-west1", "europe-west1-b", named, 3, web},
		{"unnamed", config.DefaultRegion, "us-central1-a", unnamed, 1, nil},
		{"unnamed", "europe-west1", "europe-west1-b", unnamed, 1, nil},
		{"invalid-name", config.DefaultRegion, "us-central1-a", invalid, 1, nil},
		{"invalid-name", "europe-west1", "europe-west1-b", invalid, 1, nil},
	} {
		t.Run(tt.zone+"/"+tt.name, func(t *testing.T) {
			opts := config.NewOptions(config.WithProjectID("seed-project"), config.WithRegion(tt.region))
			provider := gce.New(opts)
			network := vpc.New(opts)
			network.CreateDefaultNetwork(t.Context(), "seed-project")
			provider.SetNetworkLookup(network)
			fixture, err := seed.Load([]byte(tt.fixture))
			if err != nil {
				t.Fatal(err)
			}
			if err := seed.Apply(t.Context(), fixture, seed.Target{Compute: provider}); err != nil {
				t.Fatal(err)
			}

			handler := compute.New(provider)
			const root = "/compute/v1/projects/seed-project"
			rec := seedVMRequest(t, handler, http.MethodGet, root+"/aggregated/instances", http.StatusOK)
			var listing struct {
				Items map[string]struct {
					Instances []seedVM `json:"instances"`
				} `json:"items"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &listing); err != nil {
				t.Fatal(err)
			}

			vms := listing.Items["zones/"+tt.zone].Instances
			if len(vms) != tt.count {
				t.Fatalf("want %d VMs in %s, got %v", tt.count, tt.zone, listing.Items)
			}
			checkSeedVMs(t, handler, vms, root+"/zones/"+tt.zone, tt.wantNames)
		})
	}
}

func checkSeedVMs(t *testing.T, handler http.Handler, vms []seedVM, zonePath string, wantNames []string) {
	t.Helper()

	names := make(map[string]bool)
	for _, vm := range vms {
		if err := driver.ValidateGCPResourceName(vm.Name); err != nil {
			t.Fatalf("invalid seeded name: %v", err)
		}
		if names[vm.Name] {
			t.Fatalf("duplicate name: %q", vm.Name)
		}
		names[vm.Name] = true
		path := zonePath + "/instances/" + vm.Name
		if !strings.HasSuffix(vm.Zone, zonePath) || !strings.HasSuffix(vm.SelfLink, path) {
			t.Fatalf("incorrect VM links: %+v", vm)
		}

		rec := seedVMRequest(t, handler, http.MethodGet, path, http.StatusOK)
		var got seedVM
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Name != vm.Name || got.Zone != vm.Zone || got.SelfLink != vm.SelfLink || got.Status != "RUNNING" {
			t.Fatalf("unexpected instance: %+v, want %+v", got, vm)
		}

		seedVMRequest(t, handler, http.MethodPost, path+"/stop", http.StatusOK)
		stopped := seedVMRequest(t, handler, http.MethodGet, path, http.StatusOK)
		if err := json.Unmarshal(stopped.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Status != "TERMINATED" {
			t.Fatalf("stopped VM status: %q, want TERMINATED", got.Status)
		}
		seedVMRequest(t, handler, http.MethodDelete, path, http.StatusOK)
		seedVMRequest(t, handler, http.MethodGet, path, http.StatusNotFound)
	}
	for _, name := range wantNames {
		if !names[name] {
			t.Errorf("missing seeded VM %q", name)
		}
	}
}

func seedVMRequest(t *testing.T, handler http.Handler, method, path string, want int) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, path, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}

	return rec
}
