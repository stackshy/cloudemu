package eventgrid

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// egSnapshot is the full serialized state of the Event Grid mock: the custom
// event buses (topics) and the separate system-topic delivery buses, each keyed
// by name with its rules, per-rule targets, and buffered events. busData and
// ruleData are built from unexported fields and nested stores, so they are
// promoted to exported snapshot forms; the target store's value type
// (driver.Target) is fully exported and round-trips through the generic memstore
// helper. A rule's parsed filter/destination are NOT serialized: they are
// deterministically re-derived from the rule's raw ARM properties (rule.Description)
// on restore, exactly as PutRule derives them. The mutexes, the wired HTTP
// client / Service Bus / Functions deliverers, the monitoring backend, and
// *config.Options are intentionally not captured.
type egSnapshot struct {
	Buses       map[string]*busSnapshot `json:"buses,omitempty"`
	SystemBuses map[string]*busSnapshot `json:"systemBuses,omitempty"`
	// Namespaces holds the Event Grid namespaces (v2) with their topics,
	// subscriptions and queued events, keyed like the store.
	Namespaces map[string]*Namespace `json:"namespaces,omitempty"`

	Domains             map[string]*domainData                        `json:"domains,omitempty"`
	SystemTopics        map[string]*systemTopicData                   `json:"systemTopics,omitempty"`
	ScopedSubscriptions map[string]driver.EventGridScopedSubscription `json:"scopedSubscriptions,omitempty"`
}

// busSnapshot mirrors busData, promoting its nested rule store and its buffered
// event log.
type busSnapshot struct {
	Info   driver.EventBusInfo      `json:"info"`
	Rules  map[string]*ruleSnapshot `json:"rules,omitempty"`
	Events []driver.Event           `json:"events,omitempty"`
	// Key1Gen and Key2Gen count the rotations of a topic's access keys.
	Key1Gen int `json:"key1Gen,omitempty"`
	Key2Gen int `json:"key2Gen,omitempty"`
}

// ruleSnapshot mirrors ruleData, promoting its nested target store. The parsed
// filter/dest are omitted (re-derived from Rule.Description on restore).
type ruleSnapshot struct {
	Rule    driver.Rule     `json:"rule"`
	Targets json.RawMessage `json:"targets,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Event Grid holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	buses, err := snapshotBuses(m.buses)
	if err != nil {
		return nil, err
	}

	systemBuses, err := snapshotBuses(m.systemBuses)
	if err != nil {
		return nil, err
	}

	m.namespaces.mu.RLock()
	defer m.namespaces.mu.RUnlock()

	return snapshot.Encoded(egSnapshot{
		Buses: buses, SystemBuses: systemBuses, Namespaces: m.namespaces.byID,
		Domains: m.domains.All(), SystemTopics: m.systemTopics.All(), ScopedSubscriptions: m.scopedSubs.All(),
	})
}

func snapshotBuses(store *memstore.Store[*busData]) (map[string]*busSnapshot, error) {
	if store.Len() == 0 {
		return nil, nil
	}

	out := make(map[string]*busSnapshot, store.Len())

	for name, bd := range store.All() {
		bs, err := snapshotBus(bd)
		if err != nil {
			return nil, err
		}

		out[name] = bs
	}

	return out, nil
}

func snapshotBus(bd *busData) (*busSnapshot, error) {
	bs := &busSnapshot{Info: bd.info, Key1Gen: bd.key1Gen, Key2Gen: bd.key2Gen}

	if len(bd.events) > 0 {
		bs.Events = make([]driver.Event, len(bd.events))
		copy(bs.Events, bd.events)
	}

	if bd.rules.Len() > 0 {
		bs.Rules = make(map[string]*ruleSnapshot, bd.rules.Len())

		for name, rd := range bd.rules.All() {
			targets, err := rd.targets.Snapshot()
			if err != nil {
				return nil, fmt.Errorf("eventgrid: snapshot targets: %w", err)
			}

			bs.Rules[name] = &ruleSnapshot{Rule: rd.rule, Targets: targets}
		}
	}

	return bs, nil
}

// Restore rebuilds every custom and system bus under its original name (rules
// under their names, targets under their ids); each rule's filter/destination is
// re-derived from its raw ARM properties so PutEvents delivery behaves as before.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap egSnapshot
	if err := seg.Decode(&snap); err != nil {
		return fmt.Errorf("eventgrid: parse snapshot: %w", err)
	}

	// The publishes and deliveries queued or in flight belong to the state being
	// replaced.
	m.resourceEvents.Reset()
	m.deliveries.Reset()

	for _, bs := range snap.Buses {
		fillTopicDefaults(&bs.Info)
	}

	if err := restoreBuses(m.buses, snap.Buses); err != nil {
		return err
	}

	namespaces := snap.Namespaces
	if namespaces == nil {
		namespaces = map[string]*Namespace{}
	}

	m.namespaces.mu.Lock()
	m.namespaces.byID = namespaces
	m.namespaces.mu.Unlock()

	m.restoreResources(&snap)

	return restoreBuses(m.systemBuses, snap.SystemBuses)
}

// restoreResources replaces the domains, system topics and scope-bound event
// subscriptions. Their delivery rules come back with the system buses.
func (m *Mock) restoreResources(snap *egSnapshot) {
	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	m.domains.Clear()
	m.systemTopics.Clear()
	m.scopedSubs.Clear()

	for key, d := range snap.Domains {
		if d.Topics == nil {
			d.Topics = map[string]struct{}{}
		}

		m.domains.Set(key, d)
	}

	for key, d := range snap.SystemTopics {
		if d.Subscriptions == nil {
			d.Subscriptions = map[string]json.RawMessage{}
		}

		m.systemTopics.Set(key, d)
	}

	for key, sub := range snap.ScopedSubscriptions {
		m.scopedSubs.Set(key, sub)
	}
}

// fillTopicDefaults fills the settings a topic of an older saved state lacks.
func fillTopicDefaults(info *driver.EventBusInfo) {
	info.InputSchema = cmp.Or(info.InputSchema, defaultInputSchema)
	info.PublicNetworkAccess = cmp.Or(info.PublicNetworkAccess, defaultPublicNetworkAccess)
}

func restoreBuses(store *memstore.Store[*busData], buses map[string]*busSnapshot) error {
	for name, bs := range buses {
		bd, err := restoreBus(bs)
		if err != nil {
			return err
		}

		store.Set(name, bd)
	}

	return nil
}

func restoreBus(bs *busSnapshot) (*busData, error) {
	bd := &busData{
		info:    bs.Info,
		rules:   memstore.New[*ruleData](),
		key1Gen: bs.Key1Gen,
		key2Gen: bs.Key2Gen,
	}

	if len(bs.Events) > 0 {
		bd.events = make([]driver.Event, len(bs.Events))
		copy(bd.events, bs.Events)
	}

	for name, rs := range bs.Rules {
		rd := &ruleData{
			rule:    rs.Rule,
			targets: memstore.New[driver.Target](),
			filter:  parseSubscriptionFilter(rs.Rule.Description),
			dest:    parseSubscriptionDestination(rs.Rule.Description),
		}

		if len(rs.Targets) > 0 {
			if err := rd.targets.LoadSnapshot(rs.Targets); err != nil {
				return nil, fmt.Errorf("eventgrid: restore targets: %w", err)
			}
		}

		bd.rules.Set(name, rd)
	}

	return bd, nil
}
