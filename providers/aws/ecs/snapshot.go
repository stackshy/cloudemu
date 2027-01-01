package ecs

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/container/containerengine"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// ecsSnapshot is the full serialized state of the ECS mock. Every store holds a
// fully-exported driver type (or []driver.Tag / string), so each round-trips
// through the generic memstore helper keyed by its resource id: ARNs and the
// "cluster/name", "family:revision" composite keys survive unchanged, so a
// restore is transparent to clients. The dynamic-host-port counter is preserved
// so newly placed bridge-mode ports do not collide with restored ones. The
// mutexes, the optional wired deps (launcher, logs, registrar), and the
// in-flight taskSettle transients are not serialized. A settle window is a
// sub-few-second overlay, so a restored task is observed in its final
// state, matching how EC2 excludes its own settle windows.
type ecsSnapshot struct {
	Clusters          json.RawMessage `json:"clusters,omitempty"`
	TaskDefs          json.RawMessage `json:"taskDefs,omitempty"`
	Tasks             json.RawMessage `json:"tasks,omitempty"`
	Services          json.RawMessage `json:"services,omitempty"`
	Instances         json.RawMessage `json:"instances,omitempty"`
	Tags              json.RawMessage `json:"tags,omitempty"`
	Settings          json.RawMessage `json:"settings,omitempty"`
	Attributes        json.RawMessage `json:"attributes,omitempty"`
	EngineHandles     json.RawMessage `json:"engineHandles,omitempty"`
	CapacityProviders json.RawMessage `json:"capacityProviders,omitempty"`
	TaskSets          json.RawMessage `json:"taskSets,omitempty"`
	Deployments       json.RawMessage `json:"serviceDeployments,omitempty"`
	Revisions         json.RawMessage `json:"serviceRevisions,omitempty"`
	PortCounter       uint32          `json:"portCounter,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. ECS holds no bulk
// object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap ecsSnapshot
	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	snap.PortCounter = m.portCounter.Load()

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotStores(snap *ecsSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.Clusters, m.clusters.Snapshot},
		{&snap.TaskDefs, m.taskDefs.Snapshot},
		{&snap.Tasks, m.tasks.Snapshot},
		{&snap.Services, m.services.Snapshot},
		{&snap.Instances, m.instances.Snapshot},
		{&snap.Tags, m.tags.Snapshot},
		{&snap.Settings, m.settings.Snapshot},
		{&snap.Attributes, m.attributes.Snapshot},
		{&snap.EngineHandles, m.engineHandles.Snapshot},
		{&snap.CapacityProviders, m.capacityProviders.Snapshot},
		{&snap.TaskSets, m.taskSets.Snapshot},
		{&snap.Deployments, m.serviceDeployments.Snapshot},
		{&snap.Revisions, m.serviceRevisions.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("ecs: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

// Restore rebuilds the mock's state under the original identities (ARNs and the
// composite keys), so a restored task/service/cluster resolves exactly as before.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap ecsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("ecs: parse snapshot: %w", err)
	}

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	m.portCounter.Store(snap.PortCounter)

	return nil
}

func (m *Mock) restoreStores(snap *ecsSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.Clusters, m.clusters.LoadSnapshot},
		{snap.TaskDefs, m.taskDefs.LoadSnapshot},
		{snap.Tasks, m.tasks.LoadSnapshot},
		{snap.Services, m.services.LoadSnapshot},
		{snap.Instances, m.instances.LoadSnapshot},
		{snap.Tags, m.tags.LoadSnapshot},
		{snap.Settings, m.settings.LoadSnapshot},
		{snap.Attributes, m.attributes.LoadSnapshot},
		{snap.EngineHandles, m.engineHandles.LoadSnapshot},
		{snap.CapacityProviders, m.capacityProviders.LoadSnapshot},
		{snap.TaskSets, m.taskSets.LoadSnapshot},
		{snap.Deployments, m.serviceDeployments.LoadSnapshot},
		{snap.Revisions, m.serviceRevisions.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("ecs: restore store: %w", err)
		}
	}

	return nil
}

// ReconcileEngines runs the containers of every engine-backed task again and
// records the new handles. A task that ran to completion has no handle and
// stays as it ended.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.ContainerEngine == nil {
		return nil
	}

	return reconcile.Each("task", m.engineHandles.Keys(), func(arn string) error { return m.rerunTask(ctx, arn) })
}

func (m *Mock) rerunTask(ctx context.Context, arn string) error {
	// Whoever drops the handle owns the task's containers (see stopEngineTask).
	if !m.engineHandles.Delete(arn) {
		return nil
	}

	task, ok := m.tasks.Get(arn)
	if !ok || task.LastStatus == statusStopped {
		return nil
	}

	td, ok := m.resolveTaskDef(task.TaskDefinitionARN)
	if !ok {
		return errors.Newf(errors.NotFound, "task definition %q not found", task.TaskDefinitionARN)
	}

	handle, _, err := containerengine.Run(ctx, m.opts.ContainerEngine, config.ContainerRunSpec{
		Name: trailingID(arn), Containers: engineContainers(td),
	})
	if err != nil || handle == "" {
		return err
	}

	m.engineHandles.Set(arn, handle)

	if !m.setRuntimeID(arn, handle) {
		// Stopped meanwhile, and the stop found no handle.
		m.reapEngine(ctx, arn)
	}

	return nil
}

// setRuntimeID records the engine handle on the containers of a task and
// reports whether the task still runs.
func (m *Mock) setRuntimeID(arn, handle string) bool {
	m.placeMu.Lock()
	defer m.placeMu.Unlock()

	task, ok := m.tasks.Get(arn)
	if !ok || task.LastStatus == statusStopped {
		return false
	}

	updated := task.Clone()
	for i := range updated.Containers {
		updated.Containers[i].RuntimeID = handle
	}

	m.tasks.Set(arn, updated)

	return true
}
