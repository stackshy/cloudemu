package containerinstances

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/containerinstances/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// ciSnapshot is the full serialized state of the Azure Container Instances mock.
// The groups store holds an unexported *groupData whose fields (the container
// group plus its engine-backed flag) are unexported, so it is
// promoted to an exported form keyed by the composite ARM key
// (subscription/resourceGroup/name). The wired opts and the live container-engine
// workload and its handle are not serialized: a restored group reports its stored
// state until ReconcileEngines runs it again.
type ciSnapshot struct {
	Groups map[string]*groupSnapshot `json:"groups,omitempty"`
}

// groupSnapshot mirrors groupData (all fields unexported).
type groupSnapshot struct {
	Group        driver.ContainerGroup `json:"group"`
	EngineBacked bool                  `json:"engineBacked,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// ACI holds container-group metadata, not bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := ciSnapshot{}

	if m.groups.Len() > 0 {
		snap.Groups = make(map[string]*groupSnapshot, m.groups.Len())
		for key, gd := range m.groups.All() {
			snap.Groups[key] = &groupSnapshot{
				Group: gd.group, EngineBacked: gd.engineBacked,
			}
		}
	}

	return snapshot.Encoded(snap)
}

// Restore rebuilds the mock's state under the original identities: every
// container group's composite ARM key is preserved so a client's identifiers
// still resolve.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap ciSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("containerinstances: parse snapshot: %w", err)
	}

	// An older saved state has the keys in the case of the request.
	for _, key := range slices.Sorted(maps.Keys(snap.Groups)) {
		gs := snap.Groups[key]
		m.groups.Set(strings.ToLower(key), &groupData{group: gs.Group, engineBacked: gs.EngineBacked})
	}

	return nil
}

// ReconcileEngines runs the containers of every engine-backed group again. Only
// a group with restart policy Always is still running: the others ran to
// completion, and a second run would repeat what they did, so they keep the
// recorded result and lose the logs the engine held.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.ContainerEngine == nil {
		return nil
	}

	return reconcile.Each("container group", m.groups.Keys(), func(key string) error {
		release := m.engineOps.HoldKeys(ctx, key)
		defer release()

		data, ok := m.groups.Get(key)
		if !ok || !data.engineBacked {
			return nil
		}

		if effectiveRestartPolicy(data.group.RestartPolicy) == restartPolicyAlways {
			return m.runGroup(ctx, key, data)
		}

		m.commitRun(key, &groupData{group: data.group})

		return nil
	})
}
