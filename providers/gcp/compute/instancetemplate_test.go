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
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestInstanceTemplatesAndRegionalMIGSurviveSnapshot proves instance templates
// and regional MIGs (with their stored spec) round-trip a snapshot.
func TestInstanceTemplatesAndRegionalMIGSurviveSnapshot(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	spec := json.RawMessage(`{"name":"it1","properties":{"machineType":"e2-small"}}`)
	if err := m.CreateInstanceTemplateGCP(t.Context(), driver.GCPInstanceTemplate{Name: "it1", Spec: spec}); err != nil {
		t.Fatalf("CreateInstanceTemplateGCP: %v", err)
	}

	if err := m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{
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

	got, err := restored.GetInstanceTemplateGCP(t.Context(), "", "", "it1")
	if err != nil || string(got.Spec) != string(spec) {
		t.Fatalf("template after restore: %+v, %v", got, err)
	}

	igm, err := restored.GetInstanceGroupManagerGCP(t.Context(), "", "us-central1", "rmig")
	if err != nil || igm.Region != "us-central1" || igm.Zone != "" || igm.TargetSize != 2 {
		t.Fatalf("regional MIG after restore: %+v, %v", igm, err)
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
			if err := m.CreateInstanceTemplateGCP(t.Context(), driver.GCPInstanceTemplate{Name: tmpl}); err != nil {
				t.Fatal(err)
			}
		}

		patched := driver.GCPInstanceGroupManager{Name: "patched", Zone: testZone, InstanceTemplate: "base"}
		if err := m.CreateInstanceGroupManagerGCP(t.Context(), patched); err != nil {
			t.Fatal(err)
		}

		var insertErr, patchErr, deleteErr error

		var wg sync.WaitGroup

		wg.Go(func() {
			insertErr = m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "inserted", Zone: testZone, InstanceTemplate: name})
		})
		wg.Go(func() {
			ctx := t.Context()
			patchErr = m.UpdateInstanceGroupManagerGCP(ctx, "", testZone, "patched", func(igm driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error) {
				igm.InstanceTemplate = name
				return igm, nil
			})
		})
		wg.Go(func() { deleteErr = m.DeleteInstanceTemplateGCP(t.Context(), "", "", name) })
		wg.Wait()

		_, getErr := m.GetInstanceTemplateGCP(t.Context(), "", "", name)

		kept := getErr == nil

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

	ghost := driver.GCPInstanceGroupManager{Name: "g", Zone: testZone, InstanceTemplate: "ghost"}
	if err := m.CreateInstanceGroupManagerGCP(t.Context(), ghost); !cerrors.IsNotFound(err) {
		t.Fatalf("insert naming a missing template = %v, want NotFound", err)
	}

	if err := m.CreateInstanceTemplateGCP(t.Context(), driver.GCPInstanceTemplate{Name: "it"}); err != nil {
		t.Fatal(err)
	}

	group := driver.GCPInstanceGroupManager{Name: "g", Zone: testZone, InstanceTemplate: "it", TargetSize: 2}
	if err := m.CreateInstanceGroupManagerGCP(t.Context(), group); err != nil {
		t.Fatal(err)
	}

	err := m.UpdateInstanceGroupManagerGCP(t.Context(), "", testZone, "g", func(igm driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error) {
		igm.Spec = json.RawMessage(`{"versions":[{"instanceTemplate":"global/instanceTemplates/ghost"}]}`)
		return igm, nil
	})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("patch naming a missing version template = %v, want NotFound", err)
	}

	if got, err := m.GetInstanceGroupManagerGCP(t.Context(), "", testZone, "g"); err != nil || string(got.Spec) != "" || got.TargetSize != 2 {
		t.Fatalf("a refused patch changed the group: %+v, %v", got, err)
	}

	if err = m.UpdateInstanceGroupManagerGCP(t.Context(), "", testZone, "missing", nil); !cerrors.IsNotFound(err) {
		t.Fatalf("patch of a missing group = %v", err)
	}
}

func TestNodeGroupWriteKeepsTemplatesAndSpec(t *testing.T) {
	ctx, m := t.Context(), newTestMock()
	for _, name := range []string{"gone", "kept"} {
		if err := m.CreateInstanceTemplateGCP(ctx, driver.GCPInstanceTemplate{Name: name}); err != nil {
			t.Fatal(err)
		}
	}

	pool := driver.GCPInstanceGroupManager{Name: "pool", Zone: testZone, TargetSize: 2}
	if _, err := m.SwapNodeGroupGCP(ctx, &pool); err != nil {
		t.Fatal(err)
	}

	err := m.UpdateInstanceGroupManagerGCP(ctx, "", testZone, "pool", func(igm driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error) {
		igm.InstanceTemplate = "gone"
		igm.Spec = json.RawMessage(`{"description":"d","instanceTemplate":"gone",` +
			`"versions":[{"instanceTemplate":"gone"},{"instanceTemplate":"kept"}]}`)

		return igm, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	resized := pool
	resized.TargetSize = 5

	undo, err := m.SwapNodeGroupGCP(ctx, &resized)
	if err != nil {
		t.Fatal(err)
	}

	const spec = `{"description":"d","instanceTemplate":"gone",` +
		`"versions":[{"instanceTemplate":"gone"},{"instanceTemplate":"kept"}]}`

	check := func(size int) {
		t.Helper()

		got, err := m.GetInstanceGroupManagerGCP(ctx, "", testZone, "pool")
		if err != nil || got.TargetSize != size || got.InstanceTemplate != "gone" || string(got.Spec) != spec {
			t.Fatalf("group = %+v, %v, want size %d with its template and spec", got, err, size)
		}

		// The group still names both templates, so neither can be deleted.
		for _, name := range []string{"gone", "kept"} {
			if err := m.DeleteInstanceTemplateGCP(ctx, "", "", name); cerrors.ReasonOf(err) != netdriver.GCPReasonResourceInUse {
				t.Fatalf("delete of template %s = %v, want in use", name, err)
			}
		}
	}

	check(5)
	undo()
	check(2)
}

