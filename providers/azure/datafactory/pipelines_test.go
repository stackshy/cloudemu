package datafactory

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

func putPipeline(m *Mock, name string, props map[string]any) (*driver.Pipeline, error) {
	return m.CreateOrUpdatePipeline(context.Background(), driver.PipelineConfig{
		ResourceGroup: "rg1",
		FactoryName:   "adf1",
		Name:          name,
		Properties:    props,
	})
}

func activity(name string, typeProps map[string]any) map[string]any {
	return map[string]any{"name": name, "type": "Copy", "typeProperties": typeProps}
}

func ref(kind, name string) map[string]any {
	return map[string]any{"type": kind, "referenceName": name}
}

func newPipelineMock(t *testing.T) *Mock {
	t.Helper()

	m := newMock()
	mustCreate(t, m, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})
	mustCreateLS(t, m, "rg1", "adf1", "ls1")

	if _, err := m.CreateOrUpdateDataset(context.Background(), driver.DatasetConfig{
		ResourceGroup: "rg1", FactoryName: "adf1", Name: "ds1",
		Properties: datasetProps("DelimitedText", "ls1"),
	}); err != nil {
		t.Fatalf("create ds1: %v", err)
	}

	return m
}

func TestPipelineValidation(t *testing.T) {
	m := newPipelineMock(t)

	bad := map[string]map[string]any{
		"nil properties":     nil,
		"activities object":  {"activities": map[string]any{}},
		"activity no name":   {"activities": []any{map[string]any{"type": "Copy"}}},
		"activity no type":   {"activities": []any{map[string]any{"name": "a"}}},
		"duplicate activity": {"activities": []any{activity("a", nil), activity("A", nil)}},
		"missing dataset": {"activities": []any{
			activity("a", map[string]any{"dataset": ref("DatasetReference", "nope")}),
		}},
		"missing nested pipeline": {"activities": []any{
			activity("a", map[string]any{"activities": []any{
				activity("b", map[string]any{"pipeline": ref("PipelineReference", "nope")}),
			}}),
		}},
		"nested activity no name": {"activities": []any{
			activity("loop", map[string]any{"activities": []any{map[string]any{"type": "Wait"}}}),
		}},
		"nested activity no type": {"activities": []any{
			activity("if", map[string]any{"ifFalseActivities": []any{map[string]any{"name": "a"}}}),
		}},
		"switch case activity no type": {"activities": []any{
			activity("switch", map[string]any{"cases": []any{
				map[string]any{"activities": []any{map[string]any{"name": "a"}}},
			}}),
		}},
		"typed Go maps": {"activities": []map[string]any{
			activity("a", map[string]any{"dataset": map[string]string{"type": "DatasetReference", "referenceName": "nope"}}),
		}},
	}

	for name, props := range bad {
		if _, err := putPipeline(m, "pl", props); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: err = %v, want InvalidArgument", name, err)
		}
	}

	good := map[string]map[string]any{
		"empty":                {},
		"self reference":       {"activities": []any{activity("a", map[string]any{"pipeline": ref("PipelineReference", "pl")})}},
		"expression reference": {"activities": []any{activity("a", map[string]any{"dataset": ref("DatasetReference", "@item().name")})}},
	}

	for name, props := range good {
		if _, err := putPipeline(m, "pl", props); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The stored pipeline is a JSON copy, so it neither shares memory with the
// caller's values nor hides a secret inside raw bytes.
func TestPipelineStoresDecodedJSON(t *testing.T) {
	m := newPipelineMock(t)
	holder := struct{ Tags []string }{Tags: []string{"before"}}

	if _, err := putPipeline(m, "pl", map[string]any{
		"holder": holder,
		"secret": json.RawMessage(`{"type":"SecureString","value":"hunter2"}`),
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	holder.Tags[0] = "after"

	got, _, err := m.GetPipeline(context.Background(), "rg1", "adf1", "pl", "")
	if err != nil {
		t.Fatalf("GetPipeline: %v", err)
	}

	want := map[string]any{
		"holder": map[string]any{"Tags": []any{"before"}},
		"secret": map[string]any{"type": "SecureString", "value": secureStringMask},
	}
	if !reflect.DeepEqual(got.Properties, want) {
		t.Errorf("properties = %#v, want %#v", got.Properties, want)
	}
}

func TestPipelineReferencesBlockDelete(t *testing.T) {
	ctx := context.Background()
	m := newPipelineMock(t)

	if _, err := putPipeline(m, "child", map[string]any{}); err != nil {
		t.Fatalf("create child: %v", err)
	}

	if _, err := putPipeline(m, "parent", map[string]any{"activities": []any{
		activity("copy", map[string]any{
			"dataset": ref("DatasetReference", "DS1"),
			"staging": ref("LinkedServiceReference", "ls1"),
			"child":   ref("PipelineReference", "child"),
		}),
	}}); err != nil {
		t.Fatalf("create parent: %v", err)
	}

	if _, err := m.DeleteDataset(ctx, "rg1", "adf1", "ds1"); !cerrors.IsFailedPrecondition(err) {
		t.Errorf("delete referenced dataset: %v", err)
	}

	if _, err := m.DeletePipeline(ctx, "rg1", "adf1", "child"); !cerrors.IsFailedPrecondition(err) {
		t.Errorf("delete referenced pipeline: %v", err)
	}

	for _, name := range []string{"parent", "child"} {
		if existed, err := m.DeletePipeline(ctx, "rg1", "adf1", name); err != nil || !existed {
			t.Fatalf("delete %s: existed=%v err=%v", name, existed, err)
		}
	}

	if _, err := m.DeleteDataset(ctx, "rg1", "adf1", "ds1"); err != nil {
		t.Errorf("delete dataset after pipeline: %v", err)
	}
}

func TestPipelineMaskingSnapshotAndCascade(t *testing.T) {
	ctx := context.Background()
	m := newPipelineMock(t)

	created, err := putPipeline(m, "pl", map[string]any{
		"parameters": map[string]any{"secret": map[string]any{"type": "SecureString", "value": "hunter2"}},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newMock()
	if err := restored.Restore(ctx, data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, _, err := restored.GetPipeline(ctx, "rg1", "adf1", "pl", "")
	if err != nil {
		t.Fatalf("GetPipeline after restore: %v", err)
	}

	if got.ETag != created.ETag || got.ID != created.ID {
		t.Errorf("identity not preserved: %+v vs %+v", got, created)
	}

	params, _ := got.Properties["parameters"].(map[string]any)
	secret, _ := params["secret"].(map[string]any)

	if secret["value"] != secureStringMask {
		t.Errorf("secure value not masked: %v", secret["value"])
	}

	if err := restored.DeleteFactory(ctx, "rg1", "adf1"); err != nil {
		t.Fatalf("DeleteFactory: %v", err)
	}

	mustCreate(t, restored, driver.FactoryConfig{Name: "adf1", ResourceGroup: "rg1", Location: "eastus"})

	if list, err := restored.ListPipelinesByFactory(ctx, "rg1", "adf1"); err != nil || len(list) != 0 {
		t.Errorf("pipelines survived factory delete: %v %v", list, err)
	}
}
