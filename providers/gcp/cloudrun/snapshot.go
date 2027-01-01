package cloudrun

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Versioned = (*Mock)(nil)

// crSnapshot is the full serialized state of the Cloud Run mock. Every store
// holds a fully-exported driver value type (Job, Execution, Service, Revision),
// or, for engineHandles, a plain []string, keyed by project, location and
// id, so each round-trips through the generic memstore helper; no promotion is needed. The
// container template a job/service/revision carries (its image reference and
// command, the deployable "code") lives in those exported fields and survives
// unchanged. The wired ContainerEngine (m.opts) and the mutex are intentionally
// not serialized; a restored engineHandles entry records that a job's executions
// were engine-backed, but the real containers behind those handles do not survive
// a process restart.
type crSnapshot struct {
	Jobs          json.RawMessage `json:"jobs,omitempty"`
	Executions    json.RawMessage `json:"executions,omitempty"`
	Services      json.RawMessage `json:"services,omitempty"`
	Revisions     json.RawMessage `json:"revisions,omitempty"`
	EngineHandles json.RawMessage `json:"engineHandles,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every job, execution, service, and revision as JSON.
// IncludeBodies is unused: Cloud Run holds container references, not object
// bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var snap crSnapshot

	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Jobs, m.jobs.Snapshot},
		{&snap.Executions, m.executions.Snapshot},
		{&snap.Services, m.services.Snapshot},
		{&snap.Revisions, m.revisions.Snapshot},
		{&snap.EngineHandles, m.engineHandles.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return nil, fmt.Errorf("cloudrun: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds every job, execution, service, and revision under its original
// project, location and id, so parent references (execution->job, revision->service) survive unchanged.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap crSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cloudrun: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Jobs, m.jobs.LoadSnapshot},
		{snap.Executions, m.executions.LoadSnapshot},
		{snap.Services, m.services.LoadSnapshot},
		{snap.Revisions, m.revisions.LoadSnapshot},
		{snap.EngineHandles, m.engineHandles.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("cloudrun: restore store: %w", err)
		}
	}

	// A snapshot written before tasks stored their uid, or executions their etag
	// and update status, carries none.
	for _, exec := range m.executions.All() {
		nameTasks(exec)

		if exec.Etag == "" {
			exec.Etag = executionEtag(exec)
		}

		if exec.UpdateTime.IsZero() {
			exec.UpdateTime = exec.CompletionTime
			exec.ObservedGeneration = exec.Generation
			exec.Parallelism = exec.TaskCount
		}
	}

	// Nor does one written before revisions stored these carry them.
	for _, rev := range m.revisions.All() {
		observeRevision(rev)
	}

	return nil
}

// ReconcileEngines drops the container handles a restore brought back: the
// engine is empty, and a stale handle could name a new container. Nothing runs
// again. An execution is stored once it ran to completion, and a second run
// would repeat what the job did.
func (m *Mock) ReconcileEngines(context.Context) error {
	if m.opts.ContainerEngine == nil {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, job := range m.engineHandles.Keys() {
		m.engineHandles.Delete(job)
	}

	return nil
}
