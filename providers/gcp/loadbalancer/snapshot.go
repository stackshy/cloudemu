package loadbalancer

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// lbSnapshot is the full serialized state of the Cloud Load Balancing mock. The
// stores hold fully-exported value types and round-trip through the
// generic memstore helper; the health and attrs maps are string-keyed all the
// way down, so they serialize directly. The mutexes and *config.Options are
// intentionally not captured.
type lbSnapshot struct {
	LBs           json.RawMessage                            `json:"lbs,omitempty"`
	TargetGrp     json.RawMessage                            `json:"targetGroups,omitempty"`
	Listeners     json.RawMessage                            `json:"listeners,omitempty"`
	Rules         json.RawMessage                            `json:"rules,omitempty"`
	GCPResources  json.RawMessage                            `json:"gcpResources,omitempty"`
	ManagedGroups json.RawMessage                            `json:"managedGroups,omitempty"`
	Health        map[string]map[string]*driver.TargetHealth `json:"health,omitempty"`
	Attrs         map[string]driver.LBAttributes             `json:"attrs,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// the LB mock holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap lbSnapshot

	if err := m.snapshotStores(&snap); err != nil {
		return nil, err
	}

	m.snapshotMaps(&snap)

	return snapshot.Encoded(snap)
}

func (m *Mock) snapshotStores(snap *lbSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.LBs, m.lbs.Snapshot},
		{&snap.TargetGrp, m.tgs.Snapshot},
		{&snap.Listeners, m.listeners.Snapshot},
		{&snap.Rules, m.rules.Snapshot},
		{&snap.GCPResources, m.gcpResources.Snapshot},
		{&snap.ManagedGroups, m.managedGroups.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("gcp loadbalancer: snapshot store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

func (m *Mock) snapshotMaps(snap *lbSnapshot) {
	m.healthMu.RLock()
	if len(m.health) > 0 {
		snap.Health = make(map[string]map[string]*driver.TargetHealth, len(m.health))

		for arn, tg := range m.health {
			inner := make(map[string]*driver.TargetHealth, len(tg))
			for id, h := range tg {
				inner[id] = h
			}

			snap.Health[arn] = inner
		}
	}
	m.healthMu.RUnlock()

	m.attrsMu.RLock()
	if len(m.attrs) > 0 {
		snap.Attrs = make(map[string]driver.LBAttributes, len(m.attrs))
		for k, v := range m.attrs {
			snap.Attrs[k] = v
		}
	}
	m.attrsMu.RUnlock()
}

// Restore rebuilds the mock's state under the original identities: every ARN and
// target id round-trips unchanged.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap lbSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("gcp loadbalancer: parse snapshot: %w", err)
	}

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	m.restoreMaps(&snap)
	m.settleRules()

	return nil
}

// settleRules makes every restored rule active: no call is left that would
// finish a create or delete the snapshot caught in the middle. A rule and a
// listener of an old snapshot get the defaults a new one is stored with.
func (m *Mock) settleRules() {
	for _, arn := range m.lbs.Keys() {
		m.lbs.Update(arn, func(lb driver.LBInfo) driver.LBInfo {
			lb.State = lbStateActive
			lb.Tags = maps.Clone(lb.Tags)

			if lb.Tags == nil {
				lb.Tags = map[string]string{}
			}

			fillRuleDefaults(lb.Tags)

			return lb
		})
	}

	for _, arn := range m.listeners.Keys() {
		m.listeners.Update(arn, func(li driver.ListenerInfo) driver.ListenerInfo {
			li.Protocol = cmp.Or(li.Protocol, protoTCP)
			return li
		})
	}
}

func (m *Mock) restoreStores(snap *lbSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.LBs, m.lbs.LoadSnapshot},
		{snap.TargetGrp, m.tgs.LoadSnapshot},
		{snap.Listeners, m.listeners.LoadSnapshot},
		{snap.Rules, m.rules.LoadSnapshot},
		{snap.GCPResources, m.gcpResources.LoadSnapshot},
		{snap.ManagedGroups, m.managedGroups.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("gcp loadbalancer: restore store: %w", err)
		}
	}

	return nil
}

func (m *Mock) restoreMaps(snap *lbSnapshot) {
	if len(snap.Health) > 0 {
		m.healthMu.Lock()
		for arn, tg := range snap.Health {
			m.health[arn] = tg
		}
		m.healthMu.Unlock()
	}

	if len(snap.Attrs) > 0 {
		m.attrsMu.Lock()
		for k, v := range snap.Attrs {
			m.attrs[k] = v
		}
		m.attrsMu.Unlock()
	}
}
