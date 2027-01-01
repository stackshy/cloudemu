package pipelines_test

import (
	"context"
	"testing"

	"github.com/databricks/databricks-sdk-go/service/pipelines"
	"github.com/stretchr/testify/require"
)

// TestPipelineKeepsWholeSpec creates and edits a pipeline with settings the
// emulator does not use: they come back, and an edit drops what it leaves out.
func TestPipelineKeepsWholeSpec(t *testing.T) {
	w := newPipelineClient(t)
	ctx := context.Background()

	made, err := w.Pipelines.Create(ctx, pipelines.CreatePipeline{
		Name: "orders", Configuration: map[string]string{"env": "v1"},
		Clusters:            []pipelines.PipelineCluster{{Label: "default", NumWorkers: 1}},
		Libraries:           []pipelines.PipelineLibrary{{Notebook: &pipelines.NotebookLibrary{Path: "/Shared/orders"}}},
		AllowDuplicateNames: true,
	})
	require.NoError(t, err)

	got, err := w.Pipelines.GetByPipelineId(ctx, made.PipelineId)
	require.NoError(t, err)
	require.Equal(t, made.PipelineId, got.Spec.Id)
	require.Equal(t, "dbfs:/pipelines/"+made.PipelineId, got.Spec.Storage)
	require.Equal(t, "v1", got.Spec.Configuration["env"])
	require.Equal(t, 1, got.Spec.Clusters[0].NumWorkers)
	require.Equal(t, "/Shared/orders", got.Spec.Libraries[0].Notebook.Path)
	require.NotZero(t, got.LastModified)

	require.NoError(t, w.Pipelines.Update(ctx, pipelines.EditPipeline{PipelineId: made.PipelineId, Name: "orders", Catalog: "main"}))

	run, err := w.Pipelines.StartUpdate(ctx, pipelines.StartUpdate{PipelineId: made.PipelineId})
	require.NoError(t, err)

	got, err = w.Pipelines.GetByPipelineId(ctx, made.PipelineId)
	require.NoError(t, err)
	require.Equal(t, "main", got.Spec.Catalog)
	require.Empty(t, got.Spec.Storage)
	require.Empty(t, got.Spec.Configuration)
	require.Equal(t, run.UpdateId, got.LatestUpdates[0].UpdateId)
}
