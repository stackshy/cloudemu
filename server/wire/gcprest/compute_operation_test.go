package gcprest_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/computeop"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestWithComputeChange(t *testing.T) {
	const base = "/compute/v1/projects/p/"

	for _, tc := range []struct {
		method, path string
		want         computeop.Change
	}{
		{http.MethodPost, "zones/z/disks", computeop.Change{Project: "p", Scope: "zones/z", Collection: "disks", Type: "insert"}},
		{
			http.MethodPost, "zones/z/instances/vm/setTags",
			computeop.Change{Project: "p", Scope: "zones/z", Collection: "instances", Name: "vm", Type: "setTags"},
		},
		{http.MethodPut, "regions/r/routers/x", computeop.Change{Project: "p", Scope: "regions/r", Collection: "routers", Name: "x", Type: "update"}},
		{http.MethodPatch, "global/images/i", computeop.Change{Project: "p", Scope: "global", Collection: "images", Name: "i", Type: "patch"}},
		{http.MethodDelete, "global/images/i", computeop.Change{Project: "p", Scope: "global", Collection: "images", Name: "i", Type: "delete"}},
		{http.MethodGet, "global/images/i", computeop.Change{}},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, base+tc.path, http.NoBody)

		rp, ok := gcprest.ParsePath(r.URL.Path)
		if !ok {
			t.Fatalf("%s does not parse", tc.path)
		}

		if got, _ := computeop.Request(gcprest.WithComputeChange(r, &rp).Context()); got != tc.want {
			t.Errorf("%s %s asks for %+v, want %+v", tc.method, tc.path, got, tc.want)
		}
	}
}

// TestWriteComputeOperation: the reply is the record in the request's slot, or
// a done operation without a name when the driver keeps no records.
func TestWriteComputeOperation(t *testing.T) {
	r := httptest.NewRequestWithContext(opdriver.WithSlot(t.Context()), http.MethodDelete,
		"/compute/v1/projects/p/global/images/i", http.NoBody)
	rp, _ := gcprest.ParsePath(r.URL.Path)
	r = gcprest.WithComputeChange(r, &rp)

	reply := func() gcprest.Operation {
		w := httptest.NewRecorder()
		gcprest.WriteComputeOperation(w, r, "http://h")

		var op gcprest.Operation
		if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil {
			t.Fatal(err)
		}

		return op
	}

	const target = "http://h/compute/v1/projects/p/global/images/i"

	if op := reply(); op.Name != "" || op.Status != "DONE" || op.OperationType != "delete" || op.TargetLink != target {
		t.Errorf("reply without a record = %+v", op)
	}

	opdriver.SlotFrom(r.Context()).Fill(opdriver.Operation{
		Name: "projects/p/global/operations/op-1", Kind: opdriver.KindCompute, Parent: "projects/p/global",
		Type: "delete", Target: "projects/p/global/images/i", Progress: 100,
	})

	if op := reply(); op.Name != "op-1" || op.TargetLink != target {
		t.Errorf("reply = %+v, want the recorded operation", op)
	}
}
