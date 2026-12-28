package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestInstanceTemplatesAndRegionalMIGSurviveSnapshot proves instance templates
// and regional MIGs (with their stored spec) round-trip a snapshot.
func TestInstanceTemplatesAndRegionalMIGSurviveSnapshot(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	spec := json.RawMessage(`{"name":"it1","properties":{"machineType":"e2-small"}}`)
	if err := m.CreateInstanceTemplateGCP(t.Context(), InstanceTemplate{Name: "it1", Spec: spec}); err != nil {
		t.Fatalf("CreateInstanceTemplateGCP: %v", err)
	}

	if err := m.CreateInstanceGroupManagerGCP(t.Context(), InstanceGroupManager{
		Name: "rmig", Region: "us-central1", TargetSize: 2, InstanceTemplate: "it1", Spec: json.RawMessage(`{"name":"rmig"}`),
	}); err != nil {
		t.Fatalf("CreateInstanceGroupManagerGCP: %v", err)
	}

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newTestMock()
	if err := restored.Restore(ctx, data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, ok := restored.GetInstanceTemplateGCP("", "", "it1")
	if !ok || string(got.Spec) != string(spec) {
		t.Fatalf("template after restore: ok=%v spec=%s", ok, got.Spec)
	}

	igm, ok := restored.GetInstanceGroupManagerGCP("", "us-central1", "rmig")
	if !ok || igm.Region != "us-central1" || igm.Zone != "" || igm.TargetSize != 2 {
		t.Fatalf("regional MIG after restore: ok=%v %+v", ok, igm)
	}

	if err := restored.DeleteInstanceTemplateGCP(t.Context(), "", "", "it1"); err == nil {
		t.Fatal("delete template in use: want error")
	}
}

// TestDeleteInstanceTemplateRacesMIGWrites races a template delete against a
// MIG insert and a MIG patch naming it: either the delete wins and the write
// finds no template, or the write wins and the delete finds it in use. Run
// with -race.
func TestDeleteInstanceTemplateRacesMIGWrites(t *testing.T) {
	const rounds = 100

	for i := range rounds {
		m := newTestMock()
		name := fmt.Sprintf("it-%d", i)

		for _, tmpl := range []string{"base", name} {
			if err := m.CreateInstanceTemplateGCP(t.Context(), InstanceTemplate{Name: tmpl}); err != nil {
				t.Fatal(err)
			}
		}

		patched := InstanceGroupManager{Name: "patched", Zone: "z1", InstanceTemplate: "base"}
		if err := m.CreateInstanceGroupManagerGCP(t.Context(), patched); err != nil {
			t.Fatal(err)
		}

		var insertErr, patchErr, deleteErr error

		var wg sync.WaitGroup

		wg.Go(func() {
			insertErr = m.CreateInstanceGroupManagerGCP(t.Context(), InstanceGroupManager{Name: "inserted", Zone: "z1", InstanceTemplate: name})
		})
		wg.Go(func() {
			ctx := t.Context()
			patchErr = m.UpdateInstanceGroupManagerGCP(ctx, "", "z1", "patched", func(igm InstanceGroupManager) (InstanceGroupManager, error) {
				igm.InstanceTemplate = name
				return igm, nil
			})
		})
		wg.Go(func() { deleteErr = m.DeleteInstanceTemplateGCP(t.Context(), "", "", name) })
		wg.Wait()

		_, kept := m.GetInstanceTemplateGCP("", "", name)

		switch {
		case deleteErr == nil && (insertErr == nil || patchErr == nil):
			t.Fatalf("round %d: template deleted while a MIG write naming it landed (insert %v, patch %v)", i, insertErr, patchErr)
		case deleteErr == nil && (!cerrors.IsNotFound(insertErr) || !cerrors.IsNotFound(patchErr)):
			t.Fatalf("round %d: writes after the delete = %v, %v; want NotFound", i, insertErr, patchErr)
		case deleteErr != nil && (cerrors.ReasonOf(deleteErr) != netdriver.GCPReasonResourceInUse || !kept):
			t.Fatalf("round %d: delete = %v, template kept %v; want in use", i, deleteErr, kept)
		}
	}
}

func TestUpdateInstanceGroupManagerChecksTemplates(t *testing.T) {
	m := newTestMock()

	ghost := InstanceGroupManager{Name: "g", Zone: "z1", InstanceTemplate: "ghost"}
	if err := m.CreateInstanceGroupManagerGCP(t.Context(), ghost); !cerrors.IsNotFound(err) {
		t.Fatalf("insert naming a missing template = %v, want NotFound", err)
	}

	if err := m.CreateInstanceTemplateGCP(t.Context(), InstanceTemplate{Name: "it"}); err != nil {
		t.Fatal(err)
	}

	group := InstanceGroupManager{Name: "g", Zone: "z1", InstanceTemplate: "it", TargetSize: 2}
	if err := m.CreateInstanceGroupManagerGCP(t.Context(), group); err != nil {
		t.Fatal(err)
	}

	err := m.UpdateInstanceGroupManagerGCP(t.Context(), "", "z1", "g", func(igm InstanceGroupManager) (InstanceGroupManager, error) {
		igm.Spec = json.RawMessage(`{"versions":[{"instanceTemplate":"global/instanceTemplates/ghost"}]}`)
		return igm, nil
	})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("patch naming a missing version template = %v, want NotFound", err)
	}

	if got, _ := m.GetInstanceGroupManagerGCP("", "z1", "g"); string(got.Spec) != "" || got.TargetSize != 2 {
		t.Fatalf("a refused patch changed the group: %+v", got)
	}

	if err = m.UpdateInstanceGroupManagerGCP(t.Context(), "", "z1", "missing", nil); !cerrors.IsNotFound(err) {
		t.Fatalf("patch of a missing group = %v", err)
	}
}
