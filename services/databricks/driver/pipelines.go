package driver

import (
	"context"
	"encoding/json"
	"time"
)

// Pipelines holds the Delta Live Tables pipelines of a workspace.
// It is an optional capability of a DataPlane, found by type assertion.
type Pipelines interface {
	CreatePipeline(ctx context.Context, workspaceID string, spec PipelineSpec) (*Pipeline, error)
	GetPipeline(ctx context.Context, workspaceID, id string) (*Pipeline, error)
	ListPipelines(ctx context.Context, workspaceID string) ([]Pipeline, error)
	// EditPipeline replaces the whole spec.
	EditPipeline(ctx context.Context, workspaceID, id string, spec PipelineSpec) error
	DeletePipeline(ctx context.Context, workspaceID, id string) error
	StartPipelineUpdate(ctx context.Context, workspaceID, id string) (*PipelineUpdate, error)
	StopPipeline(ctx context.Context, workspaceID, id string) error
}

// PipelineSpec is what a pipeline runs and where.
type PipelineSpec struct {
	Name    string
	Storage string
	Catalog string
	// Settings is the JSON object of the settings, which the emulator keeps but
	// does not read.
	Settings json.RawMessage `json:",omitempty"`
}

// Pipeline is a Delta Live Tables pipeline.
type Pipeline struct {
	PipelineSpec
	ID           string
	State        string
	Creator      string
	ModifiedAt   time.Time
	LatestUpdate *PipelineUpdate `json:",omitempty"`
}

// PipelineUpdate is one run of a pipeline.
type PipelineUpdate struct {
	ID        string
	State     string
	CreatedAt time.Time
}
