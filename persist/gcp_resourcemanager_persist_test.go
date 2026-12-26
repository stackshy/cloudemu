package persist_test

import (
	"net/http"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourcemanager"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// TestGCPResourceManagerProjectsSurviveRestore covers Cloud Resource Manager
// projects: created, relabelled and deleted projects, and their operations,
// used to live only in the wire handler.
func TestGCPResourceManagerProjectsSurviveRestore(t *testing.T) {
	src := cloudemu.NewGCP()
	srcSrv := gcpserver.NewFromProvider(src)

	mustWire(t, srcSrv, []wireCall{
		{http.MethodPost, "/v1/projects", `{"projectId":"keep-me-1","name":"Keep Me","labels":{"env":"dev"}}`},
		{http.MethodPost, "/v1/projects", `{"projectId":"drop-me-1","name":"Drop Me"}`},
		{http.MethodDelete, "/v1/projects/drop-me-1", ""},
		{http.MethodPatch, "/v3/projects/keep-me-1?updateMask=labels", `{"labels":{"env":"prod"}}`},
	})

	ops, err := src.Operations.ListOperations(t.Context(), "", opdriver.Filter{Type: resourcemanager.OperationV1Create})
	if err != nil || len(ops) != 2 {
		t.Fatalf("v1 create operations = %+v, %v; want 2", ops, err)
	}

	reads := []string{"/v1/projects/keep-me-1", "/v1/projects/drop-me-1", "/v3/projects/keep-me-1", "/v1/" + ops[0].Name}

	for _, attachFirst := range []bool{true, false} {
		dst := cloudemu.NewGCP()

		var dstSrv http.Handler
		if attachFirst {
			dstSrv = gcpserver.NewFromProvider(dst)
		}

		roundTrip(t, "gcp", snapServices(t, src), snapServices(t, dst))

		if dstSrv == nil {
			dstSrv = gcpserver.NewFromProvider(dst)
		}

		assertSameReads(t, srcSrv, dstSrv, reads)

		if code, body := doWire(t, dstSrv, wireCall{http.MethodPost, "/v1/projects", `{"projectId":"drop-me-1"}`}); code != http.StatusConflict {
			t.Fatalf("re-create deleted id after restore = %d %s, want 409", code, body)
		}

		if code, body := doWire(t, dstSrv, wireCall{http.MethodPost, "/v1/projects", `{"projectId":"fresh-one-1"}`}); code != http.StatusOK {
			t.Fatalf("create after restore = %d %s", code, body)
		}
	}
}
