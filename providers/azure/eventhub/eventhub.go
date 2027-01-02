// Package eventhub is an in-memory Azure Event Hubs control plane
// (Microsoft.EventHub/namespaces). A namespace record holds its event hubs,
// consumer groups, authorization rules and network rule set, so deleting the
// namespace deletes them all.
package eventhub

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
)

var (
	_ driver.EventHub    = (*Mock)(nil)
	_ snapshot.Versioned = (*Mock)(nil)
)

const (
	statusActive           = "Active"
	provisioningSucceeded  = "Succeeded"
	defaultPartitionCount  = 4
	defaultRetentionDays   = 7
	minPartitionCount      = 1
	maxPartitionCount      = 32
	minRetentionDays       = 1
	maxRetentionDaysBasic  = 1
	maxRetentionDaysStdSKU = 7
	// maxAllocablePartitions is the most partitions any tier allows, that of a
	// Dedicated cluster. It also bounds the partition id slice of a restored hub.
	maxAllocablePartitions = 1024
)

// Mock is an in-memory Event Hubs control plane.
type Mock struct {
	containers.Reporter

	opts       *config.Options
	namespaces *memstore.Store[*namespaceData] // by lower-case name, which is global

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty Event Hubs mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, opts: opts, namespaces: memstore.New[*namespaceData](counted)}
}

// hubData is a stored event hub with its children.
type hubData struct {
	Hub            driver.Hub                      `json:"hub"`
	ConsumerGroups map[string]driver.ConsumerGroup `json:"consumerGroups"`
	Rules          map[string]ruleData             `json:"rules"`
}

// CreateOrUpdateEventHub creates or replaces an event hub.
func (m *Mock) CreateOrUpdateEventHub(
	_ context.Context, ref driver.NamespaceRef, name string, in driver.HubInput,
) (*driver.Hub, error) {
	now := m.opts.Clock.Now().UTC()

	var out driver.Hub

	err := m.mutateNamespace(ref, func(ns *namespaceData) error {
		if err := validateHub(in, ns.Namespace.SKU.Tier); err != nil {
			return err
		}

		hub, ok := ns.Hubs[entityKey(name)]
		if !ok {
			hub = &hubData{
				Hub: driver.Hub{Name: name, Status: statusActive, CreatedAt: now},
				ConsumerGroups: map[string]driver.ConsumerGroup{
					entityKey(defaultConsumerGroup): {Name: defaultConsumerGroup, CreatedAt: now, UpdatedAt: now},
				},
				Rules: map[string]ruleData{},
			}
			ns.Hubs[entityKey(name)] = hub
		}

		hub.Hub.PartitionCount = valueOr(in.PartitionCount, defaultPartitionCount)
		hub.Hub.MessageRetentionInDays = valueOr(in.MessageRetentionInDays, defaultRetentionDays)
		hub.Hub.PartitionIDs = partitionIDs(hub.Hub.PartitionCount)
		hub.Hub.UpdatedAt = now
		out = hub.Hub.Clone()

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// GetEventHub returns one event hub.
func (m *Mock) GetEventHub(_ context.Context, ref driver.NamespaceRef, name string) (*driver.Hub, error) {
	ns, err := m.namespace(ref)
	if err != nil {
		return nil, err
	}

	hub, ok := ns.Hubs[entityKey(name)]
	if !ok {
		return nil, hubNotFound(name)
	}

	out := hub.Hub.Clone()

	return &out, nil
}

// DeleteEventHub deletes an event hub with its consumer groups and rules.
func (m *Mock) DeleteEventHub(ctx context.Context, ref driver.NamespaceRef, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Subscription, ref.ResourceGroup, "Microsoft.EventHub/namespaces/eventhubs",
		ref.Name, name)

	existed := false

	err = m.mutateNamespace(ref, func(ns *namespaceData) error {
		_, existed = ns.Hubs[entityKey(name)]
		delete(ns.Hubs, entityKey(name))

		return nil
	})

	return existed, err
}

// ListEventHubs returns the event hubs of a namespace, ordered by name.
func (m *Mock) ListEventHubs(_ context.Context, ref driver.NamespaceRef) ([]driver.Hub, error) {
	ns, err := m.namespace(ref)
	if err != nil {
		return nil, err
	}

	out := make([]driver.Hub, 0, len(ns.Hubs))
	for _, name := range slices.Sorted(maps.Keys(ns.Hubs)) {
		out = append(out, ns.Hubs[name].Hub.Clone())
	}

	return out, nil
}

// hub returns the stored event hub for a read of its children. A missing
// namespace is a missing hub to them.
func (m *Mock) hub(ref driver.HubRef) (*hubData, error) {
	ns, err := m.namespace(ref.Namespace)
	if err != nil {
		return nil, hubNotFound(ref.Name)
	}

	hub, ok := ns.Hubs[entityKey(ref.Name)]
	if !ok {
		return nil, hubNotFound(ref.Name)
	}

	return hub, nil
}

// mutateHub edits an event hub atomically; the edit is dropped when fn fails.
func (m *Mock) mutateHub(ref driver.HubRef, fn func(*hubData) error) error {
	found := false

	err := m.mutateNamespace(ref.Namespace, func(ns *namespaceData) error {
		hub, ok := ns.Hubs[entityKey(ref.Name)]
		if !ok {
			return nil
		}

		found = true

		return fn(hub)
	})

	if !found {
		return hubNotFound(ref.Name)
	}

	return err
}

func hubNotFound(name string) error {
	return cerrors.New(cerrors.NotFound, "event hub not found: "+name)
}

// validateHub checks the given values against the limits of the namespace's
// tier. Premium and Dedicated allow more partitions and set retention another
// way, so its upper bound does not hold for them.
func validateHub(in driver.HubInput, tier string) error {
	if n := in.PartitionCount; n != nil {
		if *n < minPartitionCount {
			return cerrors.Newf(cerrors.InvalidArgument, "partitionCount must be at least %d", minPartitionCount)
		}

		if limit := maxPartitions(tier); *n > limit {
			return cerrors.Newf(cerrors.InvalidArgument, "partitionCount %d exceeds the maximum of %d for the %s tier",
				*n, limit, tier)
		}
	}

	if d := in.MessageRetentionInDays; d != nil {
		if *d < minRetentionDays {
			return cerrors.Newf(cerrors.InvalidArgument, "messageRetentionInDays must be at least %d", minRetentionDays)
		}

		if limit := maxRetentionDays(tier); limit > 0 && *d > limit {
			return cerrors.Newf(cerrors.InvalidArgument, "messageRetentionInDays %d exceeds the maximum of %d for the %s tier",
				*d, limit, tier)
		}
	}

	return nil
}

// maxPartitions returns the most partitions an event hub of a tier can have.
func maxPartitions(tier string) int64 {
	if maxRetentionDays(tier) > 0 {
		return maxPartitionCount
	}

	return maxAllocablePartitions
}

// maxRetentionDays returns the longest retention of a tier, or 0 for the
// tiers without the Basic and Standard limits.
func maxRetentionDays(tier string) int64 {
	switch {
	case equal(tier, "Basic"):
		return maxRetentionDaysBasic
	case equal(tier, "Standard"):
		return maxRetentionDaysStdSKU
	default:
		return 0
	}
}

// partitionIDs returns "0" to "n-1", at most maxAllocablePartitions of them,
// so a request cannot size an unbounded allocation.
func partitionIDs(count int64) []string {
	if count <= 0 {
		return []string{}
	}

	if count > maxAllocablePartitions {
		return partitionIDs(maxAllocablePartitions)
	}

	ids := make([]string, 0, count)

	for i := range count {
		ids = append(ids, strconv.FormatInt(i, 10))
	}

	return ids
}

func valueOr(v *int64, fallback int64) int64 {
	if v == nil {
		return fallback
	}

	return *v
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot saves every namespace with its event hubs, consumer groups, rules,
// keys and network rule set.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	data, err := m.namespaces.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("eventhub: snapshot namespaces: %w", err)
	}

	return snapshot.Encoded(json.RawMessage(data))
}

// entityKey identifies a child resource independently of its display name.
func entityKey(name string) string { return strings.ToLower(name) }

// Restore loads saved namespaces, migrating legacy child map keys before
// applying the state. The stored resource names and keys are not changed.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	if len(seg.State) == 0 {
		return nil
	}

	var items map[string]*namespaceData
	if err := seg.Decode(&items); err != nil {
		return fmt.Errorf("eventhub: restore namespaces: %w", err)
	}

	for key, ns := range items {
		if err := normalizeChildMaps(ns); err != nil {
			return fmt.Errorf("eventhub: restore namespace %s: %w", key, err)
		}
	}

	for key, ns := range items {
		m.namespaces.Set(key, ns)
	}

	return nil
}

// normalizeChildMaps also allocates maps omitted by older snapshots.
func normalizeChildMaps(ns *namespaceData) error {
	if ns == nil {
		return cerrors.New(cerrors.InvalidArgument, "missing namespace data")
	}

	var err error
	if ns.Hubs, err = normalizeNameKeys(ns.Hubs); err != nil {
		return err
	}

	if ns.Rules, err = normalizeNameKeys(ns.Rules); err != nil {
		return err
	}

	for _, hub := range ns.Hubs {
		if hub == nil {
			return cerrors.New(cerrors.InvalidArgument, "missing event hub data")
		}

		if hub.ConsumerGroups, err = normalizeNameKeys(hub.ConsumerGroups); err != nil {
			return err
		}

		if hub.Rules, err = normalizeNameKeys(hub.Rules); err != nil {
			return err
		}
	}

	return nil
}

// normalizeNameKeys rejects ambiguous old snapshots rather than dropping one
// of two resources that differ only in spelling.
func normalizeNameKeys[T any](items map[string]T) (map[string]T, error) {
	out := make(map[string]T, len(items))

	for name, item := range items {
		key := entityKey(name)
		if _, ok := out[key]; ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "conflicting case-insensitive resource name: %s", name)
		}

		out[key] = item
	}

	return out, nil
}
