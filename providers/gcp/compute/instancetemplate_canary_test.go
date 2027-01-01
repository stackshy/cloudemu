package compute

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestDeleteInstanceTemplateRefusedWhileCanaryVersionUsesIt proves the in-use
// check covers every versions[] template, not just the first, in zonal and
// regional groups.
func TestDeleteInstanceTemplateRefusedWhileCanaryVersionUsesIt(t *testing.T) {
	m := newTestMock()

	for _, name := range []string{"primary", "canary"} {
		if err := m.CreateInstanceTemplateGCP(t.Context(), driver.GCPInstanceTemplate{Name: name}); err != nil {
			t.Fatalf("CreateInstanceTemplateGCP %s: %v", name, err)
		}
	}

	project := m.orDefault("")
	spec := json.RawMessage(`{"versions":[` +
		`{"instanceTemplate":"projects/` + project + `/global/instanceTemplates/primary"},` +
		`{"instanceTemplate":"https://x/compute/v1/projects/` + project + `/global/instanceTemplates/canary"}]}`)

	for _, g := range []driver.GCPInstanceGroupManager{
		{Name: "zmig", Zone: "us-central1-a", InstanceTemplate: "primary", Spec: spec},
		{Name: "rmig", Region: "us-central1", InstanceTemplate: "primary", Spec: spec},
	} {
		if err := m.CreateInstanceGroupManagerGCP(t.Context(), g); err != nil {
			t.Fatalf("create MIG %s: %v", g.Name, err)
		}
	}

	if err := m.DeleteInstanceTemplateGCP(t.Context(), "", "", "canary"); err == nil {
		t.Fatal("delete canary template used by versions[1]: want error")
	}

	_ = m.DeleteInstanceGroupManagerGCP(t.Context(), "", "us-central1-a", "zmig")

	if err := m.DeleteInstanceTemplateGCP(t.Context(), "", "", "canary"); err == nil {
		t.Fatal("canary still used by the regional MIG: want error")
	}

	_ = m.DeleteInstanceGroupManagerGCP(t.Context(), "", "us-central1", "rmig")

	if err := m.DeleteInstanceTemplateGCP(t.Context(), "", "", "canary"); err != nil {
		t.Fatalf("delete canary once unused: %v", err)
	}
}
