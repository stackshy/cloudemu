package configservice

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// Inventory lists every resource of the account and region that Config can
// record, as configuration items. The provider factory backs it with the
// cross-service discovery engine. Items carry the resource's identity, tags and
// configuration; the recorder fills in the capture fields.
type Inventory func(ctx context.Context) ([]driver.ConfigurationItem, error)

// SetInventory wires the resource inventory the configuration recorder reads.
// Without one the recorder records nothing on its own.
func (m *Mock) SetInventory(inv Inventory) {
	m.inventory = inv
}

// Recording strategies.
const (
	strategyAll       = "ALL_SUPPORTED_RESOURCE_TYPES"
	strategyInclusion = "INCLUSION_BY_RESOURCE_TYPES"
	strategyExclusion = "EXCLUSION_BY_RESOURCE_TYPES"
)

// serviceLinkedPrefix starts the name of every service-linked recorder.
const serviceLinkedPrefix = "AWSConfigurationRecorderFor"

// Kinds of change to a recorded resource.
const (
	changeCreate = "CREATE"
	changeUpdate = "UPDATE"
	changeDelete = "DELETE"
)

// itemChange is one recorded change: the new item, and the one it replaces
// (nil on create).
type itemChange struct {
	kind string
	item driver.ConfigurationItem
	prev *driver.ConfigurationItem
}

// Tick records resource changes made since the last read, so change events
// reach EventBridge and SNS without anyone querying Config. It does nothing
// while no recorder is recording.
func (m *Mock) Tick(ctx context.Context, _ time.Time) bool {
	return m.syncResources(ctx)
}

// TickPhase records after every other service, so one tick sees what they changed.
func (*Mock) TickPhase() int { return config.TickPhaseRecord }

// syncResources records what changed in the account since the last sync, then
// publishes the changes and re-evaluates the rules they affect. It reports
// whether anything changed. The caller must not hold any lock: the inventory
// reads other services (and this mock's rules), and event targets may call back
// into Config.
func (m *Mock) syncResources(ctx context.Context) bool {
	changes := m.recordChanges(ctx)
	if len(changes) == 0 {
		return false
	}

	m.publishItemChanges(ctx, changes)
	m.dropDeletedEvaluations(changes)
	m.evaluateRules(ctx, nil, false)

	return true
}

// readOrder numbers the inventory reads in the order they start, so that one
// read never overwrites what a newer one recorded.
type readOrder struct {
	started  uint64 // number of the last read that started
	recorded uint64 // highest number among the recorded reads
	count    uint64 // how many reads were recorded
}

// inventoryRead is one read of the inventory: its number, and how many reads
// were recorded when it started.
type inventoryRead struct {
	number uint64
	after  uint64
}

func (m *Mock) startRead() inventoryRead {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	m.reads.started++

	return inventoryRead{number: m.reads.started, after: m.reads.count}
}

// recordChanges diffs the inventory against the recorded items and stores the
// difference. A failed inventory read records nothing; the next sync retries.
// The inventory is read without a lock, so another read can be recorded
// meanwhile. When that one started later, it saw all this one had to see, and
// this one is dropped. When it started earlier, either may be the newer one for
// a given resource, so the inventory is read again.
func (m *Mock) recordChanges(ctx context.Context) []itemChange {
	if m.inventory == nil {
		return nil
	}

	for {
		if m.activeRecordingGroup() == nil {
			return nil
		}

		read := m.startRead()

		found, err := m.inventory(ctx)
		if err != nil {
			return nil
		}

		if changes, done := m.recordRead(read, found); done {
			return changes
		}
	}
}

// recordRead stores what the inventory returned for read. done is false when the
// inventory has to be read again.
func (m *Mock) recordRead(read inventoryRead, found []driver.ConfigurationItem) (changes []itemChange, done bool) {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	// The recorder may have stopped since the read started.
	group := m.activeRecordingGroup()
	if group == nil || m.reads.recorded > read.number {
		return nil, true
	}

	if m.reads.count != read.after {
		return nil, false
	}

	m.reads.recorded = read.number
	m.reads.count++

	return m.recordInventory(group, found), true
}

// recordInventory stores the difference between found and the recorded items.
// The caller holds recMu.
func (m *Mock) recordInventory(group *driver.RecordingGroup, found []driver.ConfigurationItem) []itemChange {
	seen := make(map[string]bool, len(found))

	var changes []itemChange

	for i := range found {
		key := resourceKey(found[i].ResourceType, found[i].ResourceID)
		seen[key] = true

		if !groupRecords(group, found[i].ResourceType) {
			continue
		}

		if c, ok := m.recordItem(key, found[i]); ok {
			changes = append(changes, c)
		}
	}

	return append(changes, m.recordDeletions(group, seen)...)
}

// recordItem stores item when it differs from the last recorded one. The caller
// holds recMu.
//
//nolint:gocritic // item is copied into the store
func (m *Mock) recordItem(key string, item driver.ConfigurationItem) (itemChange, bool) {
	prev, exists := m.resources.Get(key)
	if exists && prev.Discovered && sameConfiguration(prev, &item) {
		return itemChange{}, false
	}

	item.Discovered = true
	change := itemChange{kind: changeCreate}
	item.ConfigurationState = driver.ItemStatusDiscovered

	if exists {
		p := copyItem(prev)
		change = itemChange{kind: changeUpdate, prev: &p}
		item.ConfigurationState = driver.ItemStatusOK
	}

	m.storeItem(key, &item)
	change.item = copyItem(&item)

	return change, true
}

// recordDeletions records the discovered resources the inventory no longer
// lists. A type that left the recording group keeps the items it had, but its
// deletions are still captured, as ResourceDeletedNotRecorded. The caller holds
// recMu.
func (m *Mock) recordDeletions(group *driver.RecordingGroup, seen map[string]bool) []itemChange {
	var changes []itemChange

	for _, key := range sortedKeys(m.resources.Keys()) {
		prev, ok := m.resources.Get(key)
		if !ok || !prev.Discovered || seen[key] {
			continue
		}

		status := driver.ItemStatusDeleted
		if !groupRecords(group, prev.ResourceType) {
			status = driver.ItemStatusDeletedNotRecorded
		}

		changes = append(changes, m.deleteItem(key, prev, status))
	}

	return changes
}

// deleteItem removes a resource from the current inventory and records an item
// with the given deletion status in its history. The caller holds recMu.
func (m *Mock) deleteItem(key string, prev *driver.ConfigurationItem, status string) itemChange {
	p := copyItem(prev)
	gone := copyItem(prev)
	gone.ConfigurationState = status
	gone.Configuration = ""
	gone.SupplementaryConfig = nil
	gone.Tags = nil

	m.stamp(key, &gone)
	m.appendHistory(key, &gone)
	m.resources.Delete(key)

	return itemChange{kind: changeDelete, item: gone, prev: &p}
}

// storeItem stamps item, makes it the current one and adds it to the history.
// The caller holds recMu.
func (m *Mock) storeItem(key string, item *driver.ConfigurationItem) {
	m.stamp(key, item)
	m.appendHistory(key, item)

	stored := copyItem(item)
	m.resources.Set(key, &stored)
}

// stamp fills the capture fields. State ids are epoch milliseconds, kept
// strictly increasing per resource so history stays ordered when two changes
// share a clock reading.
func (m *Mock) stamp(key string, item *driver.ConfigurationItem) {
	// The API carries times in milliseconds, so a caller can send this one back.
	item.CaptureTime = m.now().Truncate(time.Millisecond)

	if item.AccountID == "" {
		item.AccountID = m.opts.AccountID
	}

	if item.AwsRegion == "" {
		item.AwsRegion = m.opts.Region
	}

	id := item.CaptureTime.UnixMilli()

	if past, ok := m.history.Get(key); ok && len(past) > 0 {
		if last, err := strconv.ParseInt(past[len(past)-1].StateID, 10, 64); err == nil && id <= last {
			id = last + 1
		}
	}

	item.StateID = strconv.FormatInt(id, 10)
}

// appendHistory adds a copy of item to the resource's history, oldest first.
// The slice is replaced, never appended in place, so readers can use the one
// they hold.
func (m *Mock) appendHistory(key string, item *driver.ConfigurationItem) {
	past, _ := m.history.Get(key)
	next := make([]driver.ConfigurationItem, 0, len(past)+1)
	next = append(next, past...)
	m.history.Set(key, append(next, copyItem(item)))
}

func sameConfiguration(a, b *driver.ConfigurationItem) bool {
	return a.Configuration == b.Configuration &&
		a.ResourceName == b.ResourceName &&
		a.Arn == b.Arn &&
		a.AvailabilityZone == b.AvailabilityZone &&
		sameTags(a.Tags, b.Tags) &&
		sameTags(a.SupplementaryConfig, b.SupplementaryConfig)
}

func sameTags(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}

	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}

	return true
}

// activeRecordingGroup returns the group of the recorder that is recording, or
// nil when none is. A service-linked recorder has no group: the service that
// owns it picks the types, so it records nothing here.
func (m *Mock) activeRecordingGroup() *driver.RecordingGroup {
	recs := m.allRecorders()
	for i := range recs {
		if recs[i].Recording && recs[i].RecordingGroup != nil {
			return recs[i].RecordingGroup
		}
	}

	return nil
}

// evaluatedItems returns the items managed rules look at: those of the types the
// recorder covers, whether or not it is recording right now. An item kept from
// before its type left the recording group may be out of date.
func (m *Mock) evaluatedItems() []driver.ConfigurationItem {
	items := m.allItems()

	recs := m.allRecorders()
	for i := range recs {
		if group := recs[i].RecordingGroup; group != nil {
			return slices.DeleteFunc(items, func(it driver.ConfigurationItem) bool {
				return !groupRecords(group, it.ResourceType)
			})
		}
	}

	return items
}

// recordingGroupChanged applies a new recording group: resources of the types it
// added are recorded, and the managed rules follow the types it covers. The
// caller must not hold any lock.
func (m *Mock) recordingGroupChanged(ctx context.Context) {
	m.syncResources(ctx)
	m.evaluateRules(ctx, nil, false)
}

// validateRecordingGroup rejects the combinations the RecordingGroup and
// RecordingStrategy API pages rule out. With the exclusion strategy the exclusion
// list overrides resourceTypes and includeGlobalResourceTypes, so those pass.
func validateRecordingGroup(g *driver.RecordingGroup) error {
	if g == nil {
		return nil
	}

	if !knownStrategy(g.RecordingStrategy) {
		return invalidRecordingGroup("the recording strategy %q is not valid", g.RecordingStrategy)
	}

	if len(g.ExclusionByResources) > 0 && g.RecordingStrategy != strategyExclusion {
		return invalidRecordingGroup("exclusionByResourceTypes requires the recording strategy %s", strategyExclusion)
	}

	switch {
	case g.AllSupported:
		return validateAllSupported(g)
	case g.RecordingStrategy == strategyExclusion:
		return nil
	case g.RecordingStrategy == strategyAll:
		return invalidRecordingGroup("the recording strategy %s requires allSupported to be true", strategyAll)
	case g.IncludeGlobalResourceTypes:
		return invalidRecordingGroup("includeGlobalResourceTypes requires allSupported to be true")
	case len(g.ResourceTypes) == 0:
		return invalidRecordingGroup("the recording group does not name any resource type to record")
	}

	return nil
}

func validateAllSupported(g *driver.RecordingGroup) error {
	if len(g.ResourceTypes) > 0 {
		return invalidRecordingGroup("resourceTypes must be empty when allSupported is true")
	}

	if g.RecordingStrategy != "" && g.RecordingStrategy != strategyAll {
		return invalidRecordingGroup("the recording strategy %s cannot be used when allSupported is true", g.RecordingStrategy)
	}

	return nil
}

func knownStrategy(s string) bool {
	switch s {
	case "", strategyAll, strategyInclusion, strategyExclusion:
		return true
	default:
		return false
	}
}

// isGlobalIAMType reports the resource types includeGlobalResourceTypes covers.
func isGlobalIAMType(resourceType string) bool {
	switch resourceType {
	case "AWS::IAM::User", "AWS::IAM::Group", "AWS::IAM::Role", "AWS::IAM::Policy":
		return true
	default:
		return false
	}
}

// groupRecords reports whether a recording group covers a resource type.
func groupRecords(g *driver.RecordingGroup, resourceType string) bool {
	switch g.RecordingStrategy {
	case strategyInclusion:
		return containsString(g.ResourceTypes, resourceType)
	case strategyExclusion:
		return !containsString(g.ExclusionByResources, resourceType)
	case strategyAll:
		return !isGlobalIAMType(resourceType) || g.IncludeGlobalResourceTypes
	default:
		return false
	}
}

// withRecordingDefaults fills in the recording group and mode the way Config
// reports them: a recorder created without either records all supported types
// except the global IAM ones, continuously.
func withRecordingDefaults(rec *driver.ConfigurationRecorder) {
	if rec.RecordingGroup == nil {
		rec.RecordingGroup = &driver.RecordingGroup{AllSupported: true}
	}

	if g := rec.RecordingGroup; g.RecordingStrategy == "" {
		switch {
		case g.AllSupported:
			g.RecordingStrategy = strategyAll
		case len(g.ExclusionByResources) > 0:
			g.RecordingStrategy = strategyExclusion
		case len(g.ResourceTypes) > 0:
			g.RecordingStrategy = strategyInclusion
		}
	}

	if rec.RecordingMode == nil {
		rec.RecordingMode = &driver.RecordingMode{}
	}

	if rec.RecordingMode.RecordingFrequency == "" {
		rec.RecordingMode.RecordingFrequency = driver.RecordingFrequencyContinuous
	}
}
