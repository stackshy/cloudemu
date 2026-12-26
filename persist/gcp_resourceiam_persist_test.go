package persist_test

import (
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
)

// TestGCPResourceIAMPoliciesSurviveRestore round-trips the shared resource
// policy store through the provider snapshot: bindings, audit configs and etags
// must survive, and a stale etag must still be rejected afterwards.
func TestGCPResourceIAMPoliciesSurviveRestore(t *testing.T) {
	const res = "projects/p/datasets/d"

	src := cloudemu.NewGCP()

	if _, err := src.ResourceIAM.Set(res, resourceiam.Policy{
		Bindings: []resourceiam.Binding{{Role: "roles/viewer", Members: []string{"user:a@x.com"}}},
	}, ""); err != nil {
		t.Fatal(err)
	}

	set, err := src.ResourceIAM.Set(res, resourceiam.Policy{
		AuditConfigs: []resourceiam.AuditConfig{{Service: "allServices",
			AuditLogConfigs: []resourceiam.AuditLogConfig{{LogType: "ADMIN_READ"}}}},
	}, "auditConfigs")
	if err != nil {
		t.Fatal(err)
	}

	dst := cloudemu.NewGCP()
	roundTrip(t, "gcp", snapServices(t, src), snapServices(t, dst))

	got := dst.ResourceIAM.Get(res)
	if got.Etag != set.Etag || len(got.Bindings) != 1 || got.Bindings[0].Members[0] != "user:a@x.com" ||
		len(got.AuditConfigs) != 1 || got.AuditConfigs[0].Service != "allServices" {
		t.Fatalf("restored policy = %+v, want %+v", got, set)
	}

	if _, err := dst.ResourceIAM.Set(res, resourceiam.Policy{Etag: resourceiam.InitialEtag()}, ""); cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("restored store accepted a stale etag: %v", err)
	}

	if _, err := dst.ResourceIAM.Set(res, resourceiam.Policy{Etag: got.Etag}, ""); err != nil {
		t.Fatalf("restored store rejected the current etag: %v", err)
	}
}
