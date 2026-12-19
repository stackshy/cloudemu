package persist_test

import (
	"net/http"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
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

	reads := []string{
		"/v1/projects/keep-me-1", "/v1/projects/drop-me-1", "/v3/projects/keep-me-1", "/v1/operations/pc.1000000002",
	}

	for _, attachFirst := range []bool{true, false} {
		dst := cloudemu.NewGCP()

		var dstSrv http.Handler
		if attachFirst {
			dstSrv = gcpserver.NewFromProvider(dst)
		}

		roundTrip(t, "gcp", src.SnapshotServices(), dst.SnapshotServices())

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
