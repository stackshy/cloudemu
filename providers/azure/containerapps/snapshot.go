package containerapps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// caSnapshot is the full serialized state of the Container Apps mock: every
// managed environment and container app keyed by its (lowercased) ARM id. Both
// record types are fully exported and round-trip through the generic memstore
// helper, so a stop/start preserves the minted domain/fqdn/revision values.
type caSnapshot struct {
	Environments json.RawMessage `json:"environments,omitempty"`
	Apps         json.RawMessage `json:"apps,omitempty"`
	// DaprComponents and Storages are the environments' children. A snapshot
	// written before they existed has neither key.
	DaprComponents json.RawMessage `json:"daprComponents,omitempty"`
	Storages       json.RawMessage `json:"storages,omitempty"`
	// Jobs and Executions came later still.
	Jobs       json.RawMessage `json:"jobs,omitempty"`
	Executions json.RawMessage `json:"executions,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. includeAssets is unused:
// Container Apps hold no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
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

	return json.Marshal(caSnapshot{
		Environments: envs, Apps: apps, DaprComponents: dapr, Storages: storages, Jobs: jobs, Executions: executions,
	})
}

// Restore replaces the state with the snapshot. A kind of resource the snapshot
// does not have, as in one from an older version, ends up empty. A snapshot that
// does not decode leaves the state as it was.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap caSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("containerapps: parse snapshot: %w", err)
	}

	envs, envsErr := decodeStore[Environment](snap.Environments, "environments")
	apps, appsErr := decodeStore[ContainerApp](snap.Apps, "apps")
	dapr, daprErr := decodeStore[envChildRecord[DaprComponent]](snap.DaprComponents, "dapr components")
	storages, storagesErr := decodeStore[envChildRecord[EnvStorage]](snap.Storages, "storages")
	jobs, jobsErr := decodeStore[Job](snap.Jobs, "jobs")
	executions, executionsErr := decodeStore[executionRecord](snap.Executions, "executions")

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

func decodeStore[V any](data json.RawMessage, what string) (*memstore.Store[V], error) {
	s := memstore.New[V]()

	if len(data) == 0 {
		return s, nil
	}

	if err := s.LoadSnapshot(data); err != nil {
		return nil, fmt.Errorf("containerapps: restore %s: %w", what, err)
	}

	return s, nil
}
