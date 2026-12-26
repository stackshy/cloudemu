package persist_test

import (
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
)

// TestGCPResourceIAMPoliciesSurviveRestore round-trips the shared resource
// policy store through the provider snapshot: bindings, audit configs and etags
// must survive, and a stale etag must still be rejected afterwards.
func TestGCPResourceIAMPoliciesSurviveRestore(t *testing.T) {
	const res = "projects/p/datasets/d"

	src := cloudemu.NewGCP(config.WithGCPProjects("p"))

	if _, err := src.ResourceIAM.SetIamPolicy(t.Context(), res, resourceiamdriver.Policy{
		Bindings: []resourceiamdriver.Binding{{Role: "roles/viewer", Members: []string{"user:a@x.com"}}},
	}, ""); err != nil {
		t.Fatal(err)
	}

	set, err := src.ResourceIAM.SetIamPolicy(t.Context(), res, resourceiamdriver.Policy{
		AuditConfigs: []resourceiamdriver.AuditConfig{{Service: "allServices",
			AuditLogConfigs: []resourceiamdriver.AuditLogConfig{{LogType: "ADMIN_READ"}}}},
	}, "auditConfigs")
	if err != nil {
		t.Fatal(err)
	}

	dst := cloudemu.NewGCP(config.WithGCPProjects("p"))
	roundTrip(t, "gcp", snapServices(t, src), snapServices(t, dst))

	got, err := dst.ResourceIAM.GetIamPolicy(t.Context(), res)
	if err != nil {
		t.Fatal(err)
	}

	if got.Etag != set.Etag || len(got.Bindings) != 1 || got.Bindings[0].Members[0] != "user:a@x.com" ||
		len(got.AuditConfigs) != 1 || got.AuditConfigs[0].Service != "allServices" {
		t.Fatalf("restored policy = %+v, want %+v", got, set)
	}

	if _, err := dst.ResourceIAM.SetIamPolicy(t.Context(), res, resourceiamdriver.Policy{Etag: resourceiamdriver.InitialEtag()}, ""); cerrors.GetCode(err) != cerrors.Aborted {
		t.Fatalf("restored store accepted a stale etag: %v", err)
	}

	if _, err := dst.ResourceIAM.SetIamPolicy(t.Context(), res, resourceiamdriver.Policy{Etag: got.Etag}, ""); err != nil {
		t.Fatalf("restored store rejected the current etag: %v", err)
	}
}
