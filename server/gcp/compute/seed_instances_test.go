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
)

type seedVM struct {
	Name     string `json:"name"`
	Zone     string `json:"zone"`
	SelfLink string `json:"selfLink"`
	Status   string `json:"status"`
}

func TestSeedInstancesByName(t *testing.T) {
	for _, tt := range []struct {
		region, zone string
	}{
		{config.DefaultRegion, "us-central1-a"},
		{"europe-west1", "europe-west1-b"},
	} {
		t.Run(tt.zone, func(t *testing.T) {
			opts := config.NewOptions(config.WithProjectID("seed-project"), config.WithRegion(tt.region))
			provider := gce.New(opts)
			network := vpc.New(opts)
			network.CreateDefaultNetwork(t.Context(), "seed-project")
			provider.SetNetworkLookup(network)
			fixture, err := seed.Load([]byte(`{"instances":[{"name":"web","imageId":"debian-12","instanceType":"e2-micro","count":3}]}`))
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
			if len(vms) != 3 {
				t.Fatalf("want 3 VMs in %s, got %v", tt.zone, listing.Items)
			}
			checkSeedVMs(t, handler, vms, root+"/zones/"+tt.zone)
		})
	}
}

func checkSeedVMs(t *testing.T, handler http.Handler, vms []seedVM, zonePath string) {
	t.Helper()

	names := make(map[string]bool)
	for _, vm := range vms {
		if vm.Name == "" || names[vm.Name] {
			t.Fatalf("empty or duplicate name: %q", vm.Name)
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
		if got.Name != vm.Name || got.SelfLink != vm.SelfLink {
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
	for _, name := range []string{"web", "web-2", "web-3"} {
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
