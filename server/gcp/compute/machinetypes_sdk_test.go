package compute_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// newSDKMachineTypesClient builds a real google-cloud-go MachineTypesRESTClient
// pointing at the given test server. gcloud/Terraform validate a machine type
// exists (machineTypes.get) or enumerate the catalog (machineTypes.list) before
// an instance create; this exercises those wire shapes end to end.
func newSDKMachineTypesClient(t *testing.T, ts *httptest.Server) *gcpcompute.MachineTypesClient {
	t.Helper()

	client, err := gcpcompute.NewMachineTypesRESTClient(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
		option.WithHTTPClient(ts.Client()),
	)
	if err != nil {
		t.Fatalf("NewMachineTypesRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return client
}

func newMachineTypesTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	srv := gcpserver.New(gcpserver.Drivers{Compute: cloudP.GCE, Operations: cloudP.Operations})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	return ts
}

func TestSDKMachineTypesGet(t *testing.T) {
	client := newSDKMachineTypesClient(t, newMachineTypesTestServer(t))
	ctx := context.Background()

	mt, err := client.Get(ctx, &computepb.GetMachineTypeRequest{
		Project:     testProject,
		Zone:        testZone,
		MachineType: "e2-medium",
	})
	if err != nil {
		t.Fatalf("MachineTypes.Get: %v", err)
	}

	if mt.GetName() != "e2-medium" {
		t.Fatalf("Name = %q, want e2-medium", mt.GetName())
	}

	if mt.GetGuestCpus() != 2 {
		t.Fatalf("GuestCpus = %d, want 2", mt.GetGuestCpus())
	}

	if mt.GetMemoryMb() != 4096 {
		t.Fatalf("MemoryMb = %d, want 4096", mt.GetMemoryMb())
	}

	if mt.GetSelfLink() == "" {
		t.Fatal("SelfLink is empty")
	}
}

func TestSDKMachineTypesGetUnknown(t *testing.T) {
	client := newSDKMachineTypesClient(t, newMachineTypesTestServer(t))

	if _, err := client.Get(context.Background(), &computepb.GetMachineTypeRequest{
		Project:     testProject,
		Zone:        testZone,
		MachineType: "nonexistent-type",
	}); err == nil {
		t.Fatal("MachineTypes.Get for unknown type returned nil error, want NotFound")
	}
}

func TestSDKMachineTypesList(t *testing.T) {
	client := newSDKMachineTypesClient(t, newMachineTypesTestServer(t))
	ctx := context.Background()

	it := client.List(ctx, &computepb.ListMachineTypesRequest{
		Project: testProject,
		Zone:    testZone,
	})

	found := false
	count := 0
	listed := map[string]bool{}

	for {
		mt, err := it.Next()
		if err == iterator.Done {
			break
		}

		if err != nil {
			t.Fatalf("MachineTypes.List iterate: %v", err)
		}

		count++

		listed[mt.GetName()] = true

		if mt.GetName() == "n1-standard-1" {
			found = true

			if mt.GetGuestCpus() != 1 {
				t.Fatalf("n1-standard-1 GuestCpus = %d, want 1", mt.GetGuestCpus())
			}
		}
	}

	if count == 0 {
		t.Fatal("MachineTypes.List returned no items")
	}

	if !found {
		t.Fatal("MachineTypes.List did not include n1-standard-1")
	}

	for _, name := range []string{"c2-standard-4", "a2-highgpu-1g", "m2-ultramem-208"} {
		if !listed[name] {
			t.Errorf("MachineTypes.List did not include %s", name)
		}
	}
}

// TestSDKMachineTypesGetMatchesInsert verifies that machine types accepted by
// instances.insert (such as c2-standard-4 and custom shapes) resolve 200 on
// machineTypes.get with sensible specs, while invalid names still 404.
func TestSDKMachineTypesGetMatchesInsert(t *testing.T) {
	ts := newMachineTypesTestServer(t)
	instances := newSDKInstancesClient(t, ts)
	machineTypes := newSDKMachineTypesClient(t, ts)
	ctx := context.Background()

	mustInsert(t, instances, testZone, &computepb.Instance{
		Name:        ptrStr("mt-c2-vm"),
		MachineType: ptrStr("zones/" + testZone + "/machineTypes/c2-standard-4"),
	})

	cases := []struct {
		name     string
		wantCPUs int32
		wantMem  int32
	}{
		{"c2-standard-4", 4, 16384},
		{"n2-custom-4-8192", 4, 8192},
		{"c3-standard-4-lssd", 4, 16384},
		{"e2-custom-micro-1024", 2, 1024},
		{"n2-highcpu-4", 4, 4096},
		{"c3-highcpu-4", 4, 8192},
		{"a2-highgpu-1g", 12, 87040},
		{"a2-megagpu-16g", 96, 1392640},
		{"a3-highgpu-8g", 208, 1916928},
		{"a3-edgegpu-8g", 208, 1916928},
		{"g2-standard-4", 4, 16384},
		{"c2d-highcpu-4", 4, 8192},
		{"c4-standard-4", 4, 15360},
		{"m1-megamem-96", 96, 1468006},
		{"n1-megamem-96", 96, 1468006},
		{"m2-ultramem-208", 208, 6029312},
		{"n1-standard-8", 8, 30720},
		{"n1-highcpu-2", 2, 1843},
		{"n2-highmem-128", 128, 884736},
		{"x4-480-6t-metal", 480, 6291456},
	}

	for _, tc := range cases {
		mt, err := machineTypes.Get(ctx, &computepb.GetMachineTypeRequest{
			Project:     testProject,
			Zone:        testZone,
			MachineType: tc.name,
		})
		if err != nil {
			t.Errorf("MachineTypes.Get(%s): err=%v, want 200", tc.name, err)
			continue
		}

		if mt.GetName() != tc.name || mt.GetGuestCpus() != tc.wantCPUs || mt.GetMemoryMb() != tc.wantMem {
			t.Errorf("MachineTypes.Get(%s): got name=%q cpus=%d mem=%d, want cpus=%d mem=%d",
				tc.name, mt.GetName(), mt.GetGuestCpus(), mt.GetMemoryMb(), tc.wantCPUs, tc.wantMem)
		}
	}

	// A name with a valid shape that Google does not offer is unknown to both.
	for i, name := range []string{"nope-99", "c2-standard-5", "a2-highgpu-3g", "n2-standard-0", "n2-standard-2251799813685248"} {
		if _, err := machineTypes.Get(ctx, &computepb.GetMachineTypeRequest{
			Project: testProject, Zone: testZone, MachineType: name,
		}); !isNotFound(err) {
			t.Errorf("MachineTypes.Get(%s): err=%v, want 404", name, err)
		}

		if _, err := instances.Insert(ctx, &computepb.InsertInstanceRequest{
			Project: testProject, Zone: testZone,
			InstanceResource: &computepb.Instance{
				Name:        ptrStr("mt-bad-" + strconv.Itoa(i)),
				MachineType: ptrStr("zones/" + testZone + "/machineTypes/" + name),
			},
		}); !isNotFound(err) {
			t.Errorf("Instances.Insert(%s): err=%v, want 404", name, err)
		}
	}
}

// TestSDKMachineTypesInvalidCustom covers custom types outside Google's limits: no
// machineTypes.get resolves them, and an instance cannot be given one.
func TestSDKMachineTypesInvalidCustom(t *testing.T) {
	ts := newMachineTypesTestServer(t)
	instances := newSDKInstancesClient(t, ts)
	machineTypes := newSDKMachineTypesClient(t, ts)
	ctx := context.Background()

	mustInsert(t, instances, testZone, &computepb.Instance{
		Name:        ptrStr("mt-stopped"),
		MachineType: ptrStr("zones/" + testZone + "/machineTypes/n2-custom-4-8192"),
	})

	stopOp, err := instances.Stop(ctx, &computepb.StopInstanceRequest{Project: testProject, Zone: testZone, Instance: "mt-stopped"})
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}

	mustWait(t, ctx, stopOp)

	for i, name := range []string{
		"custom-0-1024", "n2-custom-4-0", "e2-custom-micro-0", "n2-custom-4", "custom-4",
		"n2-custom-4-2251799813685248", "n2-custom-2147483648-1024", "n2-custom-2147483646-1024",
		"n2-custom-4-8193", "n2d-custom-6-8192", "c2-custom-4-8192",
	} {
		machineType := ptrStr("zones/" + testZone + "/machineTypes/" + name)

		if _, err := machineTypes.Get(ctx, &computepb.GetMachineTypeRequest{
			Project: testProject, Zone: testZone, MachineType: name,
		}); !isNotFound(err) {
			t.Errorf("MachineTypes.Get(%s): err=%v, want 404", name, err)
		}

		_, err := instances.Insert(ctx, &computepb.InsertInstanceRequest{
			Project: testProject, Zone: testZone,
			InstanceResource: &computepb.Instance{Name: ptrStr("mt-zero-" + strconv.Itoa(i)), MachineType: machineType},
		})
		if !hasHTTPCode(err, http.StatusBadRequest) || !strings.Contains(err.Error(), "'"+name+"'") {
			t.Errorf("Instances.Insert(%s): err=%v, want 400 naming it", name, err)
		}

		_, err = instances.SetMachineType(ctx, &computepb.SetMachineTypeInstanceRequest{
			Project: testProject, Zone: testZone, Instance: "mt-stopped",
			InstancesSetMachineTypeRequestResource: &computepb.InstancesSetMachineTypeRequest{MachineType: machineType},
		})
		if !hasHTTPCode(err, http.StatusBadRequest) || !strings.Contains(err.Error(), "'"+name+"'") {
			t.Errorf("Instances.SetMachineType(%s): err=%v, want 400 naming it", name, err)
		}
	}
}

func isNotFound(err error) bool {
	return hasHTTPCode(err, http.StatusNotFound)
}

func hasHTTPCode(err error, code int) bool {
	var gerr *googleapi.Error

	return errors.As(err, &gerr) && gerr.Code == code
}
