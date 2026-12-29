package containerapps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/containerapps/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// caSnapshot is the full serialized state of the Container Apps mock: every
// managed environment and container app keyed by its (lowercased) ARM id. Both
// record types are fully exported and round-trip through the generic memstore
// helper, so a stop/start preserves the minted domain/fqdn/revision values.
type caSnapshot struct {
	Environments json.RawMessage `json:"environments,omitempty"`
	Apps         json.RawMessage `json:"apps,omitempty"`
	// DaprComponents and Storages are the environments' children.
	DaprComponents json.RawMessage `json:"daprComponents,omitempty"`
	Storages       json.RawMessage `json:"storages,omitempty"`
	Jobs           json.RawMessage `json:"jobs,omitempty"`
	Executions     json.RawMessage `json:"executions,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Container Apps hold no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	envs, err := m.envs.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("containerapps: snapshot environments: %w", err)
	}

	apps, err := m.apps.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("containerapps: snapshot apps: %w", err)
	}

	dapr, err := m.dapr.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("containerapps: snapshot dapr components: %w", err)
	}

	storages, err := m.storages.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("containerapps: snapshot storages: %w", err)
	}

	jobs, err := m.jobs.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("containerapps: snapshot jobs: %w", err)
	}

	executions, err := m.executions.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("containerapps: snapshot executions: %w", err)
	}

	return snapshot.Encoded(caSnapshot{
		Environments: envs, Apps: apps, DaprComponents: dapr, Storages: storages, Jobs: jobs, Executions: executions,
	})
}

// Restore replaces the state with the snapshot. A store the snapshot leaves out
// ends up empty. A snapshot that does not decode leaves the state as it was.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap caSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("containerapps: parse snapshot: %w", err)
	}

	envs, envsErr := decodeStore[driver.Environment](snap.Environments, "environments", memstore.WithCounter(m.writes))
	apps, appsErr := decodeStore[driver.ContainerApp](snap.Apps, "apps", memstore.WithCounter(m.writes))
	dapr, daprErr := decodeStore[envChildRecord[driver.DaprComponent]](snap.DaprComponents, "dapr components", memstore.WithCounter(m.writes))
	storages, storagesErr := decodeStore[envChildRecord[driver.EnvStorage]](snap.Storages, "storages", memstore.WithCounter(m.writes))
	jobs, jobsErr := decodeStore[driver.Job](snap.Jobs, "jobs", memstore.WithCounter(m.writes))
	executions, executionsErr := decodeStore[executionRecord](snap.Executions, "executions", memstore.WithCounter(m.writes))

	if err := errors.Join(envsErr, appsErr, daprErr, storagesErr, jobsErr, executionsErr); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	replaceStore(m.envs, envs)
	replaceStore(m.apps, apps)
	replaceStore(m.dapr, dapr)
	replaceStore(m.storages, storages)
	replaceStore(m.jobs, jobs)
	replaceStore(m.executions, executions)

	return nil
}

func replaceStore[V any](dst, src *memstore.Store[V]) {
	dst.Clear()

	for k, v := range src.All() {
		dst.Set(k, v)
	}
}

func decodeStore[V any](data json.RawMessage, what string, counted memstore.Option) (*memstore.Store[V], error) {
	s := memstore.New[V](counted)

	if len(data) == 0 {
		return s, nil
	}

	if err := s.LoadSnapshot(data); err != nil {
		return nil, fmt.Errorf("containerapps: restore %s: %w", what, err)
	}

	return s, nil
}
