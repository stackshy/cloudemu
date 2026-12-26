package gcprest_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// checkGolden compares the reply WriteJSON sends for v with a golden file.
func checkGolden(t *testing.T, name string, v any) {
	t.Helper()

	want, err := os.ReadFile(filepath.Join("testdata", name+".golden"))
	if err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	gcprest.WriteJSON(w, 200, v)

	if got := w.Body.String(); got != string(want) {
		t.Errorf("%s:\n got %s\nwant %s", name, got, want)
	}
}

func TestLongRunningOperationGolden(t *testing.T) {
	const name = "projects/p/locations/us/operations/op-1"

	response := json.RawMessage(`{"@type":"type.googleapis.com/x.Widget","name":"widget-1"}`)
	metadata := json.RawMessage(`{"@type":"type.googleapis.com/x.OperationMetadata","verb":"create"}`)

	for _, tc := range []struct {
		name               string
		op                 opdriver.Operation
		response, metadata json.RawMessage
	}{
		{"operation_lro", opdriver.Operation{Name: name}, response, metadata},
		{"operation_lro_empty", opdriver.Operation{Name: name}, nil, nil},
		{"operation_lro_canceled", opdriver.Operation{Name: name, Canceled: true}, response, metadata},
		{
			"operation_lro_failed",
			opdriver.Operation{Name: name, Err: &opdriver.Error{Code: cerrors.FailedPrecondition, Message: "widget is in use"}},
			response, metadata,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkGolden(t, tc.name, gcprest.LongRunning(&tc.op, tc.response, tc.metadata))
		})
	}
}

func computeRecord(parent, target string) *opdriver.Operation {
	at := time.Date(2025, 6, 1, 12, 0, 0, 123000000, time.UTC)

	return &opdriver.Operation{
		Name: parent + "/operations/operation-1748779200123-0000002a", Kind: opdriver.KindCompute, Parent: parent,
		Type: "insert", Target: target, Progress: 100, Created: at, Started: at, Ended: at,
	}
}

func TestComputeOperationGolden(t *testing.T) {
	zone := computeRecord("projects/p/zones/z", "projects/p/zones/z/instances/vm1")
	zone.TargetID = "42"

	checkGolden(t, "operation_compute_zone", gcprest.ComputeOperation(zone, "http://h/"))
	checkGolden(t, "operation_compute_region",
		gcprest.ComputeOperation(computeRecord("projects/p/regions/r", "projects/p/regions/r/subnetworks/s"), "http://h"))
	checkGolden(t, "operation_compute_global",
		gcprest.ComputeOperation(computeRecord("projects/p/global", "projects/p/global/networks/n"), "http://h"))
}

func TestNewDoneOperationFields(t *testing.T) {
	op := gcprest.ComputeOperation(computeRecord("projects/p/zones/z", "projects/p/zones/z/instances/vm1"), "http://h")

	if op.Status != "DONE" || op.Progress != 100 {
		t.Errorf("status = %s, progress = %d", op.Status, op.Progress)
	}

	if !strings.HasSuffix(op.TargetLink, "/instances/vm1") {
		t.Errorf("targetLink = %s", op.TargetLink)
	}

	if !strings.Contains(op.Zone, "/zones/z") {
		t.Errorf("zone = %s", op.Zone)
	}
}

func TestNewDoneOperationGlobal(t *testing.T) {
	op := gcprest.ComputeOperation(computeRecord("projects/p/global", "projects/p/global/networks/default"), "http://h")

	if op.Zone != "" || op.Region != "" {
		t.Errorf("a global operation has zone %q and region %q", op.Zone, op.Region)
	}
}

// TestComputeOperationMatchesNewDoneOperation: every field of a done delete, per scope.
func TestComputeOperationMatchesNewDoneOperation(t *testing.T) {
	const (
		at   = "2025-06-01T12:00:00.123Z"
		base = "http://h/compute/v1/"
	)

	for _, tc := range []struct{ parent, zone, region string }{
		{"projects/p/zones/z", base + "projects/p/zones/z", ""},
		{"projects/p/regions/r", "", base + "projects/p/regions/r"},
		{"projects/p/global", "", ""},
	} {
		rec := computeRecord(tc.parent, tc.parent+"/things/x")
		rec.Type = "delete"

		want := gcprest.Operation{
			Kind: "compute#operation", ID: idgen.GCPNumericID(rec.Name), Name: "operation-1748779200123-0000002a",
			OperationType: "delete", TargetLink: base + tc.parent + "/things/x", User: gcprest.OperationUser,
			Status: "DONE", Progress: 100, InsertTime: at, StartTime: at, EndTime: at,
			SelfLink: base + rec.Name, Zone: tc.zone, Region: tc.region,
		}

		if got := gcprest.ComputeOperation(rec, "http://h"); got != want {
			t.Errorf("%s:\n got %+v\nwant %+v", tc.parent, got, want)
		}
	}
}

func TestComputeOperationWithoutTarget(t *testing.T) {
	if got := gcprest.ComputeOperation(computeRecord("projects/p/global", ""), "http://h"); got.TargetLink != "" {
		t.Errorf("TargetLink = %q, want none", got.TargetLink)
	}
}

// TestRPCCodeCoversEveryCode: every canonical code has a counterpart of its
// own name; only Internal, and a code that does not exist, are Internal.
func TestRPCCodeCoversEveryCode(t *testing.T) {
	names := map[cerrors.Code]string{cerrors.Throttled: "ResourceExhausted"}

	for _, c := range cerrors.Codes() {
		want := c.String()
		if n, ok := names[c]; ok {
			want = n
		}

		if got := gcprest.RPCCode(c).String(); got != want {
			t.Errorf("RPCCode(%s) = %s, want %s", c, got, want)
		}
	}

	if got := gcprest.RPCCode(cerrors.Code(999)).String(); got != "Internal" {
		t.Errorf("RPCCode(999) = %s, want Internal", got)
	}
}
