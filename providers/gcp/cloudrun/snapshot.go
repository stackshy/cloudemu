package cloudrun

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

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

// Snapshot captures every job, execution, service, and revision as JSON.
// includeAssets is unused: Cloud Run holds container references, not object
// bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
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

	return json.Marshal(snap)
}

// Restore rebuilds every job, execution, service, and revision under its original
// project, location and id, so parent references (execution->job, revision->service) survive unchanged.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap crSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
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

	m.rekeyLegacy()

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

// rekeyLegacy moves resources of a snapshot written when the stores were keyed
// by bare id to their project and location. Ids were unique then, so an
// execution or revision finds its parent by id alone.
func (m *Mock) rekeyLegacy() {
	jobs, services := map[string]resourceRef{}, map[string]resourceRef{}

	rekey(m.jobs, func(id string, j *driver.Job) string {
		jobs[id] = m.scopeLegacy(&j.Project, &j.Location, resourceRef{})

		return jobKey(j)
	})
	rekey(m.services, func(id string, s *driver.Service) string {
		services[id] = m.scopeLegacy(&s.Project, &s.Location, resourceRef{})

		return serviceKey(s)
	})
	rekey(m.executions, func(_ string, e *driver.Execution) string {
		m.scopeLegacy(&e.Project, &e.Location, jobs[e.JobName])

		return executionKey(e)
	})
	rekey(m.revisions, func(_ string, r *driver.Revision) string {
		m.scopeLegacy(&r.Project, &r.Location, services[r.Service])

		return revisionKey(r)
	})
	rekey(m.engineHandles, func(id string, _ []string) string {
		at := jobs[id]
		at.id = id

		return at.key()
	})
}

// scopeLegacy fills an empty project and location from parent, else with the
// defaults, and returns the resulting scope.
func (m *Mock) scopeLegacy(project, location *string, parent resourceRef) resourceRef {
	*project = orDefault(*project, orDefault(parent.project, m.opts.ProjectID))
	*location = orDefault(*location, regionOrDefault(parent.location))

	return resourceRef{project: *project, location: *location}
}

// rekey moves every value stored under a bare id to newKey.
func rekey[V any](store *memstore.Store[V], newKey func(id string, v V) string) {
	for key, v := range store.All() {
		if strings.Contains(key, "/") {
			continue
		}

		store.Delete(key)
		store.Set(newKey(key, v), v)
	}
}
