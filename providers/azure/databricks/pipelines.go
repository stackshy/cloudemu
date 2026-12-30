package databricks

import (
	"context"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.Pipelines = (*Mock)(nil)

const (
	// A pipeline does no work here, so it is always idle: the SDK's Stop polls
	// for that state.
	pipelineIdle    = "IDLE"
	updateCompleted = "COMPLETED"

	defaultPipelineStorage = "dbfs:/pipelines/"
)

// CreatePipeline creates a pipeline.
func (m *Mock) CreatePipeline(ctx context.Context, workspaceID string, spec driver.PipelineSpec) (*driver.Pipeline, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	p := &driver.Pipeline{ID: idgen.UUID(), State: pipelineIdle, Creator: callerName(ctx)}
	if err := m.setPipelineSpec(p, &spec); err != nil {
		return nil, err
	}

	m.pipelines.Set(ws.key(p.ID), p)

	return clonePipeline(p), nil
}

// GetPipeline returns a pipeline by id.
func (m *Mock) GetPipeline(_ context.Context, workspaceID, id string) (*driver.Pipeline, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	p, ok := m.pipelines.Get(ws.key(id))
	if !ok {
		return nil, noPipeline(id)
	}

	return clonePipeline(p), nil
}

// ListPipelines returns the pipelines of a workspace.
func (m *Mock) ListPipelines(_ context.Context, workspaceID string) ([]driver.Pipeline, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	out := []driver.Pipeline{}

	rangeWorkspace(m.pipelines, ws, func(_ string, p *driver.Pipeline) { out = append(out, *clonePipeline(p)) })

	return out, nil
}

// EditPipeline replaces the spec of a pipeline.
func (m *Mock) EditPipeline(_ context.Context, workspaceID, id string, spec driver.PipelineSpec) error {
	return m.changePipeline(workspaceID, id, func(p *driver.Pipeline) error { return m.setPipelineSpec(p, &spec) })
}

// DeletePipeline deletes a pipeline.
func (m *Mock) DeletePipeline(_ context.Context, workspaceID, id string) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.pipelines.Delete(ws.key(id)) {
		return noPipeline(id)
	}

	return nil
}

// StartPipelineUpdate runs a pipeline, which completes at once.
func (m *Mock) StartPipelineUpdate(_ context.Context, workspaceID, id string) (*driver.PipelineUpdate, error) {
	u := driver.PipelineUpdate{ID: idgen.UUID(), State: updateCompleted, CreatedAt: m.opts.Clock.Now().UTC()}

	err := m.changePipeline(workspaceID, id, func(p *driver.Pipeline) error {
		p.LatestUpdate = &u

		return nil
	})
	if err != nil {
		return nil, err
	}

	out := u

	return &out, nil
}

// StopPipeline stops the running update; there is never one.
func (m *Mock) StopPipeline(ctx context.Context, workspaceID, id string) error {
	_, err := m.GetPipeline(ctx, workspaceID, id)

	return err
}

func (m *Mock) changePipeline(workspaceID, id string, change func(*driver.Pipeline) error) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	var changeErr error

	if !m.pipelines.Update(ws.key(id), func(p *driver.Pipeline) *driver.Pipeline {
		next := clonePipeline(p)
		if changeErr = change(next); changeErr != nil {
			return p
		}

		return next
	}) {
		return noPipeline(id)
	}

	return changeErr
}

func (m *Mock) setPipelineSpec(p *driver.Pipeline, spec *driver.PipelineSpec) error {
	if strings.TrimSpace(spec.Name) == "" {
		return errors.New(errors.InvalidArgument, "name is required")
	}

	p.PipelineSpec = *spec
	p.Settings = slices.Clone(spec.Settings)
	p.ModifiedAt = m.opts.Clock.Now().UTC()

	// A pipeline that publishes to Unity Catalog has no storage of its own.
	if p.Storage == "" && p.Catalog == "" {
		p.Storage = defaultPipelineStorage + p.ID
	}

	return nil
}

func noPipeline(id string) error {
	return errors.Newf(errors.NotFound, "The specified pipeline %s was not found.", id)
}

func clonePipeline(p *driver.Pipeline) *driver.Pipeline {
	out := *p
	out.Settings = slices.Clone(p.Settings)

	if p.LatestUpdate != nil {
		u := *p.LatestUpdate
		out.LatestUpdate = &u
	}

	return &out
}
