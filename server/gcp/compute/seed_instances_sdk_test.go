package compute_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/iterator"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/seed"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func TestSDKSeededInstanceLifecycle(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithProjectID(testProject), config.WithRegion("europe-west1"))
	t.Cleanup(func() {
		if err := cloud.Close(); err != nil {
			t.Error(err)
		}
	})

	fixtures, err := seed.Load([]byte(`{"instances":[{"name":"web","imageId":"debian-12","instanceType":"e2-micro","count":3}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := seed.Apply(ctx, fixtures, seed.Target{Compute: cloud.GCE.Mock}); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Compute: cloud.GCE, Operations: cloud.Operations}))
	t.Cleanup(srv.Close)
	client := newSDKInstancesClient(t, srv)

	const zone = "europe-west1-b"
	names := map[string]bool{"web": false, "web-2": false, "web-3": false}
	it := client.AggregatedList(ctx, &computepb.AggregatedListInstancesRequest{Project: testProject})
	for {
		pair, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, vm := range pair.Value.GetInstances() {
			if pair.Key != "zones/"+zone {
				t.Fatalf("unexpected scope %q for %q", pair.Key, vm.GetName())
			}
			seen, ok := names[vm.GetName()]
			if !ok || seen {
				t.Fatalf("unexpected or duplicate VM: %q", vm.GetName())
			}
			checkSDKSeededInstance(t, vm, vm.GetName(), zone, "RUNNING")
			names[vm.GetName()] = true
		}
	}

	for name, seen := range names {
		if !seen {
			t.Fatalf("aggregated list omitted %q", name)
		}

		get := &computepb.GetInstanceRequest{Project: testProject, Zone: zone, Instance: name}
		vm, err := client.Get(ctx, get)
		if err != nil {
			t.Fatal(err)
		}
		checkSDKSeededInstance(t, vm, name, zone, "RUNNING")

		stop, err := client.Stop(ctx, &computepb.StopInstanceRequest{Project: testProject, Zone: zone, Instance: name})
		if err != nil {
			t.Fatal(err)
		}
		mustWait(t, ctx, stop)
		vm, err = client.Get(ctx, get)
		if err != nil {
			t.Fatal(err)
		}
		checkSDKSeededInstance(t, vm, name, zone, "TERMINATED")

		del, err := client.Delete(ctx, &computepb.DeleteInstanceRequest{Project: testProject, Zone: zone, Instance: name})
		if err != nil {
			t.Fatal(err)
		}
		mustWait(t, ctx, del)

		_, err = client.Get(ctx, get)
		requireHTTPStatus(t, err, http.StatusNotFound)
	}
}

func checkSDKSeededInstance(t *testing.T, vm *computepb.Instance, name, zone, status string) {
	t.Helper()

	zonePath := "/projects/" + testProject + "/zones/" + zone
	if vm.GetName() != name || vm.GetStatus() != status ||
		!strings.HasSuffix(vm.GetZone(), zonePath) ||
		!strings.HasSuffix(vm.GetSelfLink(), zonePath+"/instances/"+name) {
		t.Fatalf("instance %q: name=%q status=%q zone=%q selfLink=%q", name, vm.GetName(), vm.GetStatus(), vm.GetZone(), vm.GetSelfLink())
	}
}
