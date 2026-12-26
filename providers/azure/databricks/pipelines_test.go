package databricks

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func TestPipelinesPerWorkspace(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	one, two := workspaceIn(t, m, "one", "eastus"), workspaceIn(t, m, "two", "eastus")

	p, err := m.CreatePipeline(ctx, one, driver.PipelineSpec{Name: "p", Settings: json.RawMessage(`{"name":"p"}`)})
	requireNoError(t, err)
	assertEqual(t, "dbfs:/pipelines/"+p.ID, p.Storage)

	for _, err := range []error{
		m.EditPipeline(ctx, two, p.ID, driver.PipelineSpec{Name: "p"}),
		m.DeletePipeline(ctx, two, p.ID),
		m.StopPipeline(ctx, two, p.ID),
	} {
		assertEqual(t, true, errors.IsNotFound(err))
	}

	_, err = m.StartPipelineUpdate(ctx, two, p.ID)
	assertEqual(t, true, errors.IsNotFound(err))

	list, err := m.ListPipelines(ctx, two)
	requireNoError(t, err)
	assertEqual(t, 0, len(list))

	requireNoError(t, m.DeleteWorkspace(ctx, validConfig().ResourceGroup, "one"))
	assertEqual(t, 0, m.pipelines.Len())
}

func TestEditPipelineReplacesSpec(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	p, err := m.CreatePipeline(ctx, "", driver.PipelineSpec{Name: "p", Storage: "/s", Settings: json.RawMessage(`{"target":"db"}`)})
	requireNoError(t, err)

	requireNoError(t, m.EditPipeline(ctx, "", p.ID, driver.PipelineSpec{Name: "q", Catalog: "c", Settings: json.RawMessage(`{}`)}))
	assertEqual(t, true, errors.IsInvalidArgument(m.EditPipeline(ctx, "", p.ID, driver.PipelineSpec{})))

	u, err := m.StartPipelineUpdate(ctx, "", p.ID)
	requireNoError(t, err)
	requireNoError(t, m.StopPipeline(ctx, "", p.ID))

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))

	got, err := restored.GetPipeline(ctx, "", p.ID)
	requireNoError(t, err)
	assertEqual(t, "q", got.Name)
	assertEqual(t, "", got.Storage)
	assertEqual(t, `{}`, string(got.Settings))
	assertEqual(t, u.ID, got.LatestUpdate.ID)
	assertEqual(t, "IDLE", got.State)

	requireNoError(t, m.DeletePipeline(ctx, "", p.ID))
	assertEqual(t, true, errors.IsNotFound(m.DeletePipeline(ctx, "", p.ID)))
}
