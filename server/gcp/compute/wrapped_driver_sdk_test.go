package compute_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/protobuf/proto"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// newWrappedServer serves a chaos-wrapped GCE backend.
func newWrappedServer(t *testing.T) (*httptest.Server, *chaos.Engine) {
	t.Helper()

	cloudP := cloudemu.NewGCP()
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{
		Compute: chaos.WrapCompute(cloudP.GCE, engine), Networking: cloudP.VPC,
	}))
	t.Cleanup(ts.Close)

	return ts, engine
}

// TestWrappedDriverKeepsGCERules runs the handler on a chaos-wrapped compute
// driver: the catalogs and the rules of the provider must still answer.
func TestWrappedDriverKeepsGCERules(t *testing.T) {
	ts, _ := newWrappedServer(t)

	const (
		zone = "zones/us-central1-a/"
		disk = `"sourceDisk":"zones/us-central1-a/disks/data"`
	)

	steps := []struct {
		name, method, path, body string
		want                     int
		message                  string
	}{
		{"zones list", "GET", "zones", "", 200, ""},
		{"zone get", "GET", "zones/us-central1-a", "", 200, ""},
		{"unknown zone get", "GET", "zones/nope-a", "", 404, "projects/p/zones/nope-a"},
		{"regions list", "GET", "regions", "", 200, ""},
		{"region get", "GET", "regions/us-central1", "", 200, ""},
		{"unknown region get", "GET", "regions/nope", "", 404, "projects/p/regions/nope"},
		{"disk types of all zones", "GET", "aggregated/diskTypes", "", 200, ""},
		{"disk types of an unknown zone", "GET", "zones/nope-a/diskTypes", "", 404, "projects/p/zones/nope-a"},
		{"autoscalers of an unknown region", "GET", "regions/nope/autoscalers", "", 404, "projects/p/regions/nope"},
		{"machine types list", "GET", zone + "machineTypes", "", 200, ""},
		{"machine type get", "GET", zone + "machineTypes/e2-micro", "", 200, ""},
		{"unknown machine type get", "GET", zone + "machineTypes/nope", "", 404, "nope"},
		{"instances of an unknown zone", "GET", "zones/nope-a/instances", "", 404, "projects/p/zones/nope-a"},
		{"insert in an unknown zone", "POST", "zones/nope-a/instances", `{"name":"v","machineType":"e2-micro"}`, 404, "projects/p/zones/nope-a"},
		{"insert without a machine type", "POST", zone + "instances", `{"name":"v"}`, 400, "resource.machineType"},
		{"insert with an unknown machine type", "POST", zone + "instances", `{"name":"v","machineType":"nope-99"}`, 404, "machineTypes/nope-99"},
		{"insert with two access configs", "POST", zone + "instances",
			`{"name":"v","machineType":"e2-micro","networkInterfaces":[{"accessConfigs":[{"name":"a"},{"name":"b"}]}]}`,
			400, "At most one access config"},
		{"insert from a missing image", "POST", zone + "instances",
			`{"name":"v","machineType":"e2-micro","disks":[{"boot":true,"initializeParams":{"sourceImage":"global/images/gone"}}]}`,
			404, "projects/p/global/images/gone"},
		{"valid insert", "POST", zone + "instances", `{"name":"vm","machineType":"e2-micro"}`, 200, ""},
		{"serial port out of range", "GET", zone + "instances/vm/serialPort?port=9", "", 400, "1 through 4"},
		{"disk in an unknown zone", "POST", "zones/nope-a/disks", `{"name":"data","sizeGb":"20"}`, 404, "projects/p/zones/nope-a"},
		{"valid disk", "POST", zone + "disks", `{"name":"data","sizeGb":"20"}`, 200, ""},
		{"snapshot with a bad name", "POST", "global/snapshots", `{"name":"BAD",` + disk + `}`, 400, "BAD"},
		{"snapshot with a bad label", "POST", "global/snapshots", `{"name":"snap",` + disk + `,"labels":{"BAD":"x"}}`, 400, "BAD"},
		{"snapshot of no disk", "POST", "global/snapshots", `{"name":"snap"}`, 400, "sourceDisk is required"},
		{"snapshot of a missing disk", "POST", "global/snapshots",
			`{"name":"snap","sourceDisk":"zones/us-central1-a/disks/gone"}`, 404, "projects/p/zones/us-central1-a/disks/gone"},
		{"valid snapshot", "POST", "global/snapshots", `{"name":"snap",` + disk + `}`, 200, ""},
		{"createSnapshot with a bad name", "POST", zone + "disks/data/createSnapshot", `{"name":"-bad"}`, 400, "-bad"},
	}

	for _, s := range steps {
		status, body := restCall(t, ts, s.method, "/compute/v1/projects/p/"+s.path, s.body)
		if status != s.want {
			t.Errorf("%s: status %d, want %d: %v", s.name, status, s.want, body)
			continue
		}

		apiErr, _ := body["error"].(map[string]any)
		if message, _ := apiErr["message"].(string); !strings.Contains(message, s.message) {
			t.Errorf("%s: message %q does not name %q", s.name, message, s.message)
		}
	}
}

// TestWrappedDriverStillInjectsFaults guards that reaching the rules through the
// wrapper does not let the instance calls skip an injected fault.
func TestWrappedDriverStillInjectsFaults(t *testing.T) {
	ts, engine := newWrappedServer(t)
	client := newSDKInstancesClient(t, ts)
	ctx := context.Background()

	insert := func(zone string) error {
		op, err := client.Insert(ctx, &computepb.InsertInstanceRequest{
			Project: testProject, Zone: zone,
			InstanceResource: &computepb.Instance{Name: proto.String("vm"), MachineType: proto.String("e2-micro")},
		})
		if err != nil {
			return err
		}

		return op.Wait(ctx)
	}

	outage := engine.Apply(chaos.ServiceOutage("compute", time.Hour))

	if err := insert(testZone); err == nil {
		t.Error("insert succeeded during a compute outage")
	}

	if status, body := restCall(t, ts, http.MethodGet, "/compute/v1/projects/p/zones/"+testZone+"/instances", ""); status < 500 {
		t.Errorf("list during a compute outage: status %d, want 5xx: %v", status, body)
	}

	outage.Stop()

	if err := insert(testZone); err != nil {
		t.Errorf("insert after the outage: %v", err)
	}
}
