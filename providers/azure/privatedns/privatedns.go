// Package privatedns provides an in-memory implementation of the Azure Private
// DNS (Microsoft.Network/privateDnsZones) store, plus its virtualNetworkLinks and
// record-set children. All ARM bodies are stored natively (their shape has no
// cross-cloud equivalent), keyed to match ARM addressing.
package privatedns

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/privatedns/driver"
)

// Compile-time check that Mock implements the Private DNS store.
var _ driver.PrivateDNS = (*Mock)(nil)

// soaSeedTTL is the TTL of the SOA record set seeded when a zone is created.
const soaSeedTTL int64 = 3600

// SOA seed field values, matching the shape real Azure Private DNS creates the
// apex SOA with. They round-trip verbatim through RecordData.
const (
	soaSeedHost        = "azureprivatedns.net"
	soaSeedEmail       = "azureprivatedns-hostmaster.microsoft.com"
	soaSeedSerial      = 1
	soaSeedRefreshTime = 3600
	soaSeedRetryTime   = 300
	soaSeedExpireTime  = 2419200
	soaSeedMinimumTTL  = 10
)

// Networks are the virtual networks a link may point at.
type Networks interface {
	// HasVirtualNetwork reports whether the network with the ARM id exists.
	HasVirtualNetwork(id string) bool
}

// pendingLinkWrite is one in-flight link write: the revision its store
// took and the link value it replaced (Previous is nil when the write
// created the link). The fields are exported so the chain round-trips
// through snapshots like the other stores.
type pendingLinkWrite struct {
	Revision uint64
	Previous *driver.VirtualNetworkLink
}

// Mock is an in-memory Private DNS store: zones plus their virtualNetworkLinks
// and record sets, each in its own keyed store.
type Mock struct {
	containers.Reporter

	// mu serializes zone deletion against link creation: a link must never
	// be stored under a zone a concurrent delete just removed (or slip past
	// its link check and survive it). Only memstore operations run under it.
	mu      sync.Mutex
	zones   *memstore.Store[driver.PrivateZone]
	links   *memstore.Store[driver.VirtualNetworkLink]
	records *memstore.Store[driver.RecordSet]
	opts    *config.Options

	linksMu sync.Mutex // guards the check of a link against the others and its write

	// Link revisions (under linksMu, counted like the links store): every
	// link write — store, update, delete, rollback restore — takes a fresh
	// revision for its key, so a create that is refused by its post-store
	// re-check can undo only its own write. linkRevisions keeps the last
	// revision per key even after the link is gone (a tombstone), and
	// sweptLinks records the revision a matching delete removed, which is
	// how a rollback tells a swept own-write from one a caller deleted.
	linkRevisions *memstore.Store[uint64]
	sweptLinks    *memstore.Store[uint64]

	// pendingLinks holds, per link key, the writes whose post-store
	// reference re-check has not resolved yet, oldest first. A refused
	// write that a newer pending write supersedes hands its previous value
	// to the successor, so overlapping refusals restore the state before
	// the oldest in-flight write — not a provisional value in between.
	pendingLinks *memstore.Store[[]pendingLinkWrite]

	// deferredLinkPurges records links whose matching-delete sweep removed
	// a provisional write (a pending chain with a previous link): the
	// extensions delete report is deferred until the chain resolves, and
	// lands only if the link ends up gone (see resolveDeferredPurgeLocked).
	deferredLinkPurges *memstore.Store[bool]

	networks Networks // nil stores a link unchecked

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Private DNS mock with the given options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:             writes,
		zones:              memstore.New[driver.PrivateZone](counted),
		links:              memstore.New[driver.VirtualNetworkLink](counted),
		records:            memstore.New[driver.RecordSet](counted),
		linkRevisions:      memstore.New[uint64](counted),
		sweptLinks:         memstore.New[uint64](counted),
		pendingLinks:       memstore.New[[]pendingLinkWrite](counted),
		deferredLinkPurges: memstore.New[bool](counted),
		opts:               opts,
	}
}

// SetNetworks wires the virtual networks in, so that a link to a missing one is
// refused.
func (m *Mock) SetNetworks(n Networks) {
	m.networks = n
}

// zoneKey keys the zone store by (resourceGroup, zone). ARM names are
// case-insensitive, so the key is lower-cased; the stored body preserves the
// original casing.
func zoneKey(rg, zone string) string {
	return strings.ToLower(rg) + "/" + strings.ToLower(zone)
}

// linkKey keys the link store by (resourceGroup, zone, link).
func linkKey(rg, zone, name string) string {
	return zoneKey(rg, zone) + "/" + strings.ToLower(name)
}

// recordKey keys the record store by (resourceGroup, zone, recordType, name).
func recordKey(rg, zone, recordType, name string) string {
	return zoneKey(rg, zone) + "/" + strings.ToUpper(recordType) + "/" + strings.ToLower(name)
}

// --- zones ---

// CreateOrUpdatePrivateZone stores zone as a full replace and reports whether it
// did not previously exist. On first create it seeds the apex SOA record set.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) CreateOrUpdatePrivateZone(
	_ context.Context, rg, name string, zone driver.PrivateZone,
) (*driver.PrivateZone, bool, error) {
	stored, err := newZone(rg, name, &zone)
	if err != nil {
		return nil, false, err
	}

	_, existed := m.zones.Get(zoneKey(rg, name))

	m.zones.Set(zoneKey(rg, name), stored)

	if !existed {
		m.seedSOA(rg, name)
	}

	out := m.withCounts(stored)

	return &out, !existed, nil
}

// CreatePrivateZoneIfAbsent creates a zone with its apex SOA record set, or
// refuses with Aborted when the resource group already has one of that name.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) CreatePrivateZoneIfAbsent(
	_ context.Context, rg, name string, zone driver.PrivateZone,
) (*driver.PrivateZone, error) {
	stored, err := newZone(rg, name, &zone)
	if err != nil {
		return nil, err
	}

	// A delete must not run between the zone and its record set.
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.zones.SetIfAbsent(zoneKey(rg, name), stored) {
		return nil, cerrors.Newf(cerrors.Aborted, "private dns zone %q already exists", name)
	}

	m.seedSOA(rg, name)

	out := m.withCounts(stored)

	return &out, nil
}

// newZone builds the zone to store under rg and name, without storing it.
func newZone(rg, name string, zone *driver.PrivateZone) (driver.PrivateZone, error) {
	if name == "" {
		return driver.PrivateZone{}, cerrors.New(cerrors.InvalidArgument, "private dns zone name is required")
	}

	stored := zone.Clone()
	stored.Name = name
	stored.ResourceGroup = rg

	return stored, nil
}

// GetPrivateZone returns the stored zone with its computed counts.
func (m *Mock) GetPrivateZone(_ context.Context, rg, name string) (*driver.PrivateZone, error) {
	zone, ok := m.zones.Get(zoneKey(rg, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "private dns zone %q not found", name)
	}

	out := m.withCounts(zone)

	return &out, nil
}

// DeletePrivateZone removes the zone and cascades to its records. Like
// Azure, it refuses while virtual network links remain: the links must
// be deleted first. Purging a resource group uses the force path in
// deletePrivateZone instead.
func (m *Mock) DeletePrivateZone(ctx context.Context, rg, name string) error {
	return m.deletePrivateZone(ctx, rg, name, false)
}

// deletePrivateZone removes the zone and cascades to its links and
// records. Unless force is set (resource-group purge), a zone that
// still has virtual network links is refused with FailedPrecondition
// and left intact, links included.
//
// A successful delete is reported to the extensions registry on both
// paths — a purge that removed a zone without reporting it would leave
// the zone's overlay entries behind for the next zone of the same name.
// The report is deferred before the lock is taken, so (defers running
// LIFO) the mutex is released before Extensions().Deleted runs.
func (m *Mock) deletePrivateZone(ctx context.Context, rg, name string, force bool) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.Network/privateDnsZones", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.zones.Has(zoneKey(rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "private dns zone %q not found", name)
	}

	if !force && m.hasVirtualNetworkLinks(rg, name) {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonCannotDeleteResource,
			"Can not delete resource before nested resources are deleted.")
	}

	// The removal arbitrates concurrent deletes of the same zone: only the
	// caller that actually removed it succeeds; the rest raced a winner.
	if !m.zones.Delete(zoneKey(rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "private dns zone %q not found", name)
	}

	for _, l := range m.links.SortedValues() {
		if !sameZone(l.ResourceGroup, l.ZoneName, rg, name) {
			continue
		}

		key := linkKey(l.ResourceGroup, l.ZoneName, l.Name)

		m.linksMu.Lock()
		m.deleteLinkLocked(key)
		m.sweptLinks.Delete(key)
		m.linksMu.Unlock()
	}

	// Pending writes and sweep markers of absent links (a swept provisional
	// write whose rollback is still in flight) belong to the zone too: drop
	// them so no rollback can resurrect a link under a deleted zone.
	m.dropZoneLinkState(rg, name)

	for _, rs := range m.records.SortedValues() {
		if sameZone(rs.ResourceGroup, rs.ZoneName, rg, name) {
			m.records.Delete(recordKey(rs.ResourceGroup, rs.ZoneName, rs.RecordType, rs.Name))
		}
	}

	return nil
}

// dropZoneLinkState drops the per-link markers (sweep, pending, deferred
// purge) of every link key under the zone, stored or absent.
func (m *Mock) dropZoneLinkState(rg, name string) {
	prefix := zoneKey(rg, name) + "/"

	m.linksMu.Lock()
	defer m.linksMu.Unlock()

	for _, k := range m.sweptLinks.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.sweptLinks.Delete(k)
		}
	}

	for _, k := range m.pendingLinks.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.pendingLinks.Delete(k)
		}
	}

	for _, k := range m.deferredLinkPurges.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.deferredLinkPurges.Delete(k)
		}
	}
}

// hasVirtualNetworkLinks reports whether any link still points at the zone.
func (m *Mock) hasVirtualNetworkLinks(rg, name string) bool {
	for _, l := range m.links.SortedValues() {
		if sameZone(l.ResourceGroup, l.ZoneName, rg, name) {
			return true
		}
	}

	return false
}

// ListPrivateZones returns the zones in rg, or all when rg is empty.
func (m *Mock) ListPrivateZones(_ context.Context, rg string) ([]driver.PrivateZone, error) {
	all := m.zones.SortedValues()

	out := make([]driver.PrivateZone, 0, len(all))

	for i := range all {
		if rg != "" && !strings.EqualFold(all[i].ResourceGroup, rg) {
			continue
		}

		out = append(out, m.withCounts(all[i]))
	}

	return out, nil
}

// seedSOA writes the apex SOA record set created alongside a new zone, so
// numberOfRecordSets starts at 1.
func (m *Mock) seedSOA(rg, zone string) {
	ttl := soaSeedTTL
	rs := driver.RecordSet{
		Name:          "@",
		ZoneName:      zone,
		ResourceGroup: rg,
		RecordType:    driver.RecordTypeSOA,
		TTL:           &ttl,
		RecordData: map[string]any{
			"soaRecord": map[string]any{
				"host":         soaSeedHost,
				"email":        soaSeedEmail,
				"serialNumber": float64(soaSeedSerial),
				"refreshTime":  float64(soaSeedRefreshTime),
				"retryTime":    float64(soaSeedRetryTime),
				"expireTime":   float64(soaSeedExpireTime),
				"minimumTtl":   float64(soaSeedMinimumTTL),
			},
		},
	}
	m.records.Set(recordKey(rg, zone, driver.RecordTypeSOA, "@"), rs.Clone())
}

// withCounts returns a copy of zone with the numberOf* counts computed from the
// live child stores.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) withCounts(zone driver.PrivateZone) driver.PrivateZone {
	out := zone.Clone()

	for _, l := range m.links.SortedValues() {
		if !sameZone(l.ResourceGroup, l.ZoneName, zone.ResourceGroup, zone.Name) {
			continue
		}

		out.NumberOfVirtualNetworkLinks++

		if l.RegistrationEnabled != nil && *l.RegistrationEnabled {
			out.NumberOfVirtualNetworkLinksWithRegistration++
		}
	}

	for _, rs := range m.records.SortedValues() {
		if sameZone(rs.ResourceGroup, rs.ZoneName, zone.ResourceGroup, zone.Name) {
			out.NumberOfRecordSets++
		}
	}

	return out
}

// --- virtual network links ---

// CreateOrUpdateVirtualNetworkLink stores link as a full replace under an
// existing zone.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) CreateOrUpdateVirtualNetworkLink(
	ctx context.Context, rg, zone, name string, link driver.VirtualNetworkLink,
) (*driver.VirtualNetworkLink, bool, error) {
	if err := m.invalidLinkReference(&link); err != nil {
		return nil, false, err
	}

	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "virtual network link name is required")
	}

	stored, created, _, revision, err := m.storeVirtualNetworkLink(rg, zone, name, &link)
	if err != nil {
		return nil, false, err
	}

	// The referenced network is re-checked after the store, outside the
	// locks: a network deleted while this create was in flight (its delete
	// cascades to its links) either is gone now — and the create is refused
	// instead of leaving a link to a dead network behind — or is deleted
	// only after this store, and that delete's sweep sees the link.
	if refErr := m.invalidLinkReference(&link); refErr != nil {
		m.undoRefusedLinkWrite(ctx, rg, zone, name, revision)

		return nil, false, refErr
	}

	if m.commitLinkWrite(linkKey(rg, zone, name), revision) {
		m.reportLinkDeleted(ctx, rg, zone, name)
	}

	return stored, created, nil
}

// storeVirtualNetworkLink stores link as a full replace under an existing
// zone. The zone check and the store write are atomic against a concurrent
// zone delete (see Mock.mu): after this the zone either still exists with
// the link under it, or the store is refused NotFound. The write takes a
// fresh link revision and reports the value it replaced (previous), so a
// refusal can undo exactly this write.
func (m *Mock) storeVirtualNetworkLink(
	rg, zone, name string, link *driver.VirtualNetworkLink,
) (stored *driver.VirtualNetworkLink, created bool, previous driver.VirtualNetworkLink, revision uint64, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.zones.Has(zoneKey(rg, zone)) {
		return nil, false, driver.VirtualNetworkLink{}, 0,
			cerrors.Newf(cerrors.NotFound, "private dns zone %q not found", zone)
	}

	storedLink := link.Clone()
	storedLink.Name = name
	storedLink.ZoneName = zone
	storedLink.ResourceGroup = rg

	m.linksMu.Lock()
	defer m.linksMu.Unlock()

	if err := m.checkLinkConflict(&storedLink); err != nil {
		return nil, false, driver.VirtualNetworkLink{}, 0, err
	}

	key := linkKey(rg, zone, name)

	previous, existed := m.links.Get(key)

	m.links.Set(key, storedLink)

	rev := m.nextLinkRevisionLocked(key)

	// A new write supersedes any sweep marker for this key: a rollback of
	// the swept write must not undo over this one (see rollbackLinkWrite).
	m.sweptLinks.Delete(key)

	// Track this write as pending until its re-check resolves: a refusal
	// rolls back through the chain (see rollbackLinkWrite).
	var prevPtr *driver.VirtualNetworkLink

	if existed {
		prev := previous.Clone()

		prevPtr = &prev
	}

	chain, _ := m.pendingLinks.Get(key)

	next := make([]pendingLinkWrite, len(chain)+1)
	copy(next, chain)
	next[len(chain)] = pendingLinkWrite{Revision: rev, Previous: prevPtr}
	m.pendingLinks.Set(key, next)

	out := storedLink.Clone()

	return &out, !existed, previous, rev, nil
}

// undoRefusedLinkWrite rolls back a store whose post-store re-check failed:
// it undoes only that write (restoring previous, or removing the link when
// the write created it). The restored previous link may itself point at a
// network deleted while the write temporarily replaced it (the delete's
// sweep only saw the write): it is re-checked outside the locks and removed
// if its network is gone.
func (m *Mock) undoRefusedLinkWrite(
	ctx context.Context, rg, zone, name string, revision uint64,
) {
	restored, restoredRev, ok, purgeDue := m.rollbackLinkWrite(rg, zone, name, revision)
	if purgeDue {
		m.reportLinkDeleted(ctx, rg, zone, name)
	}

	if !ok {
		return
	}

	if m.invalidLinkReference(&restored) != nil {
		m.deleteLinkIfRevision(ctx, rg, zone, name, restoredRev)
	}
}

// nextLinkRevisionLocked takes the next revision for key and records it as
// the key's current one. The state counter only grows and every link write
// counts against it, so its current value is fresh for a write that just
// landed; the max with the stored revision keeps the sequence strictly
// increasing even between two writes one statement apart. linksMu must be
// held, and the write being revised must already be in the store.
func (m *Mock) nextLinkRevisionLocked(key string) uint64 {
	rev := m.writes.Load()

	if cur, ok := m.linkRevisions.Get(key); ok && cur >= rev {
		rev = cur + 1
	}

	m.linkRevisions.Set(key, rev)

	return rev
}

// linkRevisionLocked returns key's current revision, 0 when none was taken.
// linksMu must be held.
func (m *Mock) linkRevisionLocked(key string) uint64 {
	rev, _ := m.linkRevisions.Get(key)

	return rev
}

// deleteLinkLocked removes the link at key and tombstones its revision.
// linksMu must be held.
func (m *Mock) deleteLinkLocked(key string) bool {
	if !m.links.Delete(key) {
		return false
	}

	m.nextLinkRevisionLocked(key)

	return true
}

// rollbackLinkWrite undoes the pending write revision through the key's
// pending chain. The zone is re-checked under mu (the lock a zone delete
// holds before taking linksMu), so a rollback never restores a link under
// a zone that is already gone: the chain is dropped instead. A write a
// newer pending write supersedes only hands its previous value to the
// successor — the successor's own rollback then restores the original
// state, not this write's provisional one. The newest pending write
// restores its previous value (nil previous removes the link again). A
// write whose record is gone was canceled by a committed successor, a
// caller delete, or a zone delete, and leaves the current state alone.
// The restored link and its new revision are returned when one was put
// back, and whether a deferred sweep purge lands now (the chain emptied
// with the link gone): the caller reports the delete outside the locks.
func (m *Mock) rollbackLinkWrite(
	rg, zone, name string, revision uint64,
) (restoredLink driver.VirtualNetworkLink, restoredRev uint64, putBack, purgeDue bool) {
	key := linkKey(rg, zone, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.linksMu.Lock()
	defer m.linksMu.Unlock()

	if !m.zones.Has(zoneKey(rg, zone)) {
		m.pendingLinks.Delete(key)
		m.sweptLinks.Delete(key)
		m.deferredLinkPurges.Delete(key)

		return driver.VirtualNetworkLink{}, 0, false, false
	}

	chain, ok := m.pendingLinks.Get(key)
	if !ok {
		return driver.VirtualNetworkLink{}, 0, false, false
	}

	idx := pendingIndex(chain, revision)
	if idx < 0 {
		return driver.VirtualNetworkLink{}, 0, false, false
	}

	if idx < len(chain)-1 {
		next := make([]pendingLinkWrite, 0, len(chain)-1)
		next = append(next, chain[:idx]...)

		spliced := chain[idx+1]
		spliced.Previous = chain[idx].Previous
		next = append(next, spliced)
		next = append(next, chain[idx+2:]...)

		m.pendingLinks.Set(key, next)

		return driver.VirtualNetworkLink{}, 0, false, false
	}

	rest := slices.Clone(chain[:idx])

	if len(rest) == 0 {
		m.pendingLinks.Delete(key)
	} else {
		m.pendingLinks.Set(key, rest)
	}

	m.sweptLinks.Delete(key)

	prev := chain[idx].Previous
	if prev == nil {
		if !m.deleteLinkLocked(key) {
			m.nextLinkRevisionLocked(key)
		}

		return driver.VirtualNetworkLink{}, 0, false, m.resolveDeferredPurgeLocked(key, len(rest) == 0)
	}

	restored := prev.Clone()

	m.links.Set(key, restored)

	restoredRev = m.nextLinkRevisionLocked(key)

	// A restored link keeps its extensions: settle (and drop) any deferred
	// purge without reporting it.
	m.resolveDeferredPurgeLocked(key, len(rest) == 0)

	return restored, restoredRev, true, false
}

// commitLinkWrite resolves a pending write whose re-check passed: its
// record and every earlier pending record for the key are dropped. An
// earlier write still in flight is canceled by the commit — its rollback
// becomes a no-op instead of undoing over the committed value. Records of
// newer writes stay: their previous value is this committed one. It
// reports whether a deferred sweep purge lands now (the chain emptied
// with the link gone, e.g. swept before the commit): the caller reports
// the delete outside the locks.
func (m *Mock) commitLinkWrite(key string, revision uint64) bool {
	m.linksMu.Lock()
	defer m.linksMu.Unlock()

	chain, ok := m.pendingLinks.Get(key)
	if !ok {
		return false
	}

	idx := pendingIndex(chain, revision)
	if idx < 0 {
		return false
	}

	rest := slices.Clone(chain[idx+1:])

	if len(rest) == 0 {
		m.pendingLinks.Delete(key)
	} else {
		m.pendingLinks.Set(key, rest)
	}

	return m.resolveDeferredPurgeLocked(key, len(rest) == 0)
}

// chainHasPrevious reports whether any pending write in the chain replaced
// an existing link: resolution may still put such a link back, so a sweep
// of the provisional value must not purge the link's extensions yet.
func chainHasPrevious(chain []pendingLinkWrite) bool {
	for i := range chain {
		if chain[i].Previous != nil {
			return true
		}
	}

	return false
}

// resolveDeferredPurgeLocked settles a deferred sweep purge for key once
// its pending chain is empty: a marker with no link stored means the sweep
// delete is final and the caller must report it (outside the locks); a
// stored link keeps its extensions and the marker is dropped. linksMu must
// be held.
func (m *Mock) resolveDeferredPurgeLocked(key string, chainEmpty bool) bool {
	if !chainEmpty {
		return false
	}

	if _, deferred := m.deferredLinkPurges.Get(key); !deferred {
		return false
	}

	m.deferredLinkPurges.Delete(key)

	_, present := m.links.Get(key)

	return !present
}

// reportLinkDeleted reports a link delete to the extensions registry: the
// deferred purge of a sweep-suppressed delete whose pending chain finally
// resolved with the link gone, reported exactly once, outside the locks.
func (m *Mock) reportLinkDeleted(ctx context.Context, rg, zone, name string) {
	var err error

	m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.Network/privateDnsZones/virtualNetworkLinks", zone, name)
}

// pendingIndex returns the position of revision in a key's pending chain,
// or -1 when the write is not pending for the key.
func pendingIndex(chain []pendingLinkWrite, revision uint64) int {
	for i := range chain {
		if chain[i].Revision == revision {
			return i
		}
	}

	return -1
}

// deleteLinkIfRevision removes the link at (rg, zone, name) only while its
// current revision is the given one, reporting the delete like a link
// delete would — unless an earlier pending write may still restore a link
// for the key, in which case the report is deferred to that resolution.
func (m *Mock) deleteLinkIfRevision(ctx context.Context, rg, zone, name string, revision uint64) {
	key := linkKey(rg, zone, name)

	m.linksMu.Lock()

	_, ok := m.links.Get(key)
	current := m.linkRevisionLocked(key)

	report := false

	if ok && current == revision {
		m.deleteLinkLocked(key)
		m.sweptLinks.Delete(key)

		// An earlier pending write may still restore its previous link:
		// defer the purge until the chain resolves instead of reporting
		// the delete now (the deferred marker lands exactly once at the
		// final outcome — and is dropped, extensions kept, if a link is
		// put back). With no previous left in the chain the delete is
		// final and reports below, as before.
		if chain, _ := m.pendingLinks.Get(key); chainHasPrevious(chain) {
			m.deferredLinkPurges.Set(key, true)
		} else {
			m.deferredLinkPurges.Delete(key)

			report = true
		}
	} else {
		ok = false
	}

	m.linksMu.Unlock()

	if !ok || !report {
		return
	}

	m.reportLinkDeleted(ctx, rg, zone, name)
}

// DeleteVirtualNetworkLinkMatching removes the link at (rg, zone, name) only
// while its current virtual network still matches — the check and the
// delete are atomic under the same lock that serializes link writes, so a
// link rewritten to another network after the caller listed it survives. It
// reports whether it removed the link; a removal is reported to the
// extensions registry and advances Generation like a plain delete.
func (m *Mock) DeleteVirtualNetworkLinkMatching(
	ctx context.Context, rg, zone, name string, match func(virtualNetworkID string) bool,
) bool {
	key := linkKey(rg, zone, name)

	m.linksMu.Lock()

	cur, ok := m.links.Get(key)
	if !ok || match == nil || !match(cur.VirtualNetworkID) {
		m.linksMu.Unlock()

		return false
	}

	// A sweep of a provisional write whose pending chain replaced an
	// existing link somewhere must not purge the link's extensions yet:
	// resolution may still put a previous link back, and only the final
	// outcome decides whether the link (and its extensions) go away. The
	// report is deferred in deferredLinkPurges and lands when the chain
	// resolves with no link stored; a restored link that a rollback's own
	// cleanup then removes reports the delete at that point instead.
	chain, _ := m.pendingLinks.Get(key)
	provisional := chainHasPrevious(chain)

	if provisional {
		m.deferredLinkPurges.Set(key, true)
	}

	m.sweptLinks.Set(key, m.linkRevisionLocked(key))
	m.deleteLinkLocked(key)
	m.linksMu.Unlock()

	if provisional {
		return true
	}

	var err error

	m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.Network/privateDnsZones/virtualNetworkLinks", zone, name)

	return true
}

// invalidLinkReference reports the refusal for a link whose virtual network
// does not exist (when networks are wired), or nil when the reference is
// usable: unchecked when no network is named or none are wired.
func (m *Mock) invalidLinkReference(link *driver.VirtualNetworkLink) error {
	if link.VirtualNetworkID == "" || m.networks == nil || m.networks.HasVirtualNetwork(link.VirtualNetworkID) {
		return nil
	}

	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonInvalidReference,
		"Resource %s referenced by resource was not found.", link.VirtualNetworkID)
}

// checkLinkConflict refuses a link whose network already has another link to the
// zone, or whose network registers its machines in another zone.
func (m *Mock) checkLinkConflict(link *driver.VirtualNetworkLink) error {
	if link.VirtualNetworkID == "" {
		return nil
	}

	key := linkKey(link.ResourceGroup, link.ZoneName, link.Name)

	all := m.links.SortedValues()
	for i := range all {
		other := &all[i]
		if linkKey(other.ResourceGroup, other.ZoneName, other.Name) == key {
			continue
		}

		if err := linkConflict(link, other); err != nil {
			return err
		}
	}

	// While updates of another link are pending, every value they replaced
	// is still visible to conflicts: a provisional replacement must not
	// free its network for a competing link (or registration zone) — an
	// earlier pending write may still commit and a later rollback then
	// restore an intermediate value, and two links to one network must
	// never coexist.
	for otherKey, chain := range m.pendingLinks.All() {
		if otherKey == key {
			continue
		}

		for i := range chain {
			prev := chain[i].Previous
			if prev == nil {
				continue
			}

			if err := linkConflict(link, prev); err != nil {
				return err
			}
		}
	}

	return nil
}

// linkConflict reports the conflict between link and another link — stored,
// or the previous value of a pending update — claiming the same network.
func linkConflict(link, other *driver.VirtualNetworkLink) error {
	if !strings.EqualFold(other.VirtualNetworkID, link.VirtualNetworkID) {
		return nil
	}

	if sameZone(other.ResourceGroup, other.ZoneName, link.ResourceGroup, link.ZoneName) {
		return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonLinkConflict,
			"Virtual network %s is already linked to private DNS zone '%s' by link '%s'.",
			link.VirtualNetworkID, link.ZoneName, other.Name)
	}

	if registers(link) && registers(other) {
		return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonLinkConflict,
			"Virtual network %s can have only one registration zone, and it is already linked to private DNS zone '%s' "+
				"with registration enabled.", link.VirtualNetworkID, other.ZoneName)
	}

	return nil
}

func registers(link *driver.VirtualNetworkLink) bool {
	return link.RegistrationEnabled != nil && *link.RegistrationEnabled
}

// GetVirtualNetworkLink returns the stored link.
func (m *Mock) GetVirtualNetworkLink(_ context.Context, rg, zone, name string) (*driver.VirtualNetworkLink, error) {
	link, ok := m.links.Get(linkKey(rg, zone, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "virtual network link %q not found", name)
	}

	out := link.Clone()

	return &out, nil
}

// UpdateVirtualNetworkLink applies a partial update (tags and/or
// registrationEnabled) to an existing link in one atomic step.
func (m *Mock) UpdateVirtualNetworkLink(
	_ context.Context, rg, zone, name string, upd driver.VirtualNetworkLinkUpdate,
) (*driver.VirtualNetworkLink, error) {
	m.linksMu.Lock()
	defer m.linksMu.Unlock()

	if link, ok := m.links.Get(linkKey(rg, zone, name)); ok && upd.RegistrationEnabled != nil {
		link.RegistrationEnabled = upd.RegistrationEnabled

		if err := m.checkLinkConflict(&link); err != nil {
			return nil, err
		}
	}

	var out driver.VirtualNetworkLink

	found, err := m.links.Mutate(linkKey(rg, zone, name), func(l *driver.VirtualNetworkLink) error {
		if upd.Tags != nil {
			l.Tags = maps.Clone(upd.Tags)
		}

		if upd.RegistrationEnabled != nil {
			v := *upd.RegistrationEnabled
			l.RegistrationEnabled = &v
		}

		out = l.Clone()

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "virtual network link %q not found", name)
	}

	// A partial update takes a fresh revision but does not cancel a
	// pending write in flight for this key: that write still owns its
	// re-check — a commit keeps the patched tags on the stored link, and
	// a refusal rolls the whole provisional write (patched tags included)
	// back to the previous value. linksMu is held by the caller, and the
	// Mutate above has landed, so the revision taken here is fresh.
	key := linkKey(rg, zone, name)

	m.nextLinkRevisionLocked(key)
	m.sweptLinks.Delete(key)

	return &out, nil
}

// DeleteVirtualNetworkLink removes the stored link.
func (m *Mock) DeleteVirtualNetworkLink(ctx context.Context, rg, zone, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.Network/privateDnsZones/virtualNetworkLinks", zone, name)

	m.linksMu.Lock()

	key := linkKey(rg, zone, name)

	_, deferred := m.deferredLinkPurges.Get(key)
	deleted := m.deleteLinkLocked(key)

	// A caller delete supersedes any sweep marker for this key, so the
	// swept write's rollback cannot resurrect the link afterwards.
	m.sweptLinks.Delete(key)
	m.pendingLinks.Delete(key)
	// The delete below reports the purge itself when it removed the link;
	// drop any deferred marker so it cannot land a second time.
	m.deferredLinkPurges.Delete(key)
	m.linksMu.Unlock()

	if !deleted {
		// The link was already gone — a sweep removed the provisional
		// write and deferred its purge, which the deferred report above
		// skips on this NotFound error. The deferred purge is still owed;
		// land it now, exactly once, keeping the NotFound return.
		if deferred {
			m.reportLinkDeleted(ctx, rg, zone, name)
		}

		return cerrors.Newf(cerrors.NotFound, "virtual network link %q not found", name)
	}

	return nil
}

// ListVirtualNetworkLinks returns the links under a zone.
func (m *Mock) ListVirtualNetworkLinks(_ context.Context, rg, zone string) ([]driver.VirtualNetworkLink, error) {
	all := m.links.SortedValues()

	out := make([]driver.VirtualNetworkLink, 0, len(all))

	for i := range all {
		if sameZone(all[i].ResourceGroup, all[i].ZoneName, rg, zone) {
			out = append(out, all[i].Clone())
		}
	}

	return out, nil
}

// --- record sets ---

// CreateOrUpdateRecordSet stores rs as a full replace under an existing zone.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) CreateOrUpdateRecordSet(
	_ context.Context, rg, zone, recordType, name string, rs driver.RecordSet,
) (*driver.RecordSet, bool, error) {
	stored, err := m.newRecordSet(rg, zone, recordType, name, &rs)
	if err != nil {
		return nil, false, err
	}

	_, existed := m.records.Get(recordKey(rg, zone, recordType, name))

	m.records.Set(recordKey(rg, zone, recordType, name), stored)

	out := stored.Clone()

	return &out, !existed, nil
}

// CreateRecordSetIfAbsent creates a record set, or refuses with Aborted when
// the zone already has one of that type and name.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) CreateRecordSetIfAbsent(
	_ context.Context, rg, zone, recordType, name string, rs driver.RecordSet,
) (*driver.RecordSet, error) {
	// A delete of the zone must not run between its check and the write.
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, err := m.newRecordSet(rg, zone, recordType, name, &rs)
	if err != nil {
		return nil, err
	}

	if !m.records.SetIfAbsent(recordKey(rg, zone, recordType, name), stored) {
		return nil, cerrors.Newf(cerrors.Aborted, "record set %q already exists", name)
	}

	out := stored.Clone()

	return &out, nil
}

// newRecordSet builds the record set to store under an existing zone, without
// storing it.
func (m *Mock) newRecordSet(rg, zone, recordType, name string, rs *driver.RecordSet) (driver.RecordSet, error) {
	if name == "" {
		return driver.RecordSet{}, cerrors.New(cerrors.InvalidArgument, "record set name is required")
	}

	if !m.zones.Has(zoneKey(rg, zone)) {
		return driver.RecordSet{}, cerrors.Newf(cerrors.NotFound, "private dns zone %q not found", zone)
	}

	if err := validateRecordData(recordType, rs.RecordData); err != nil {
		return driver.RecordSet{}, err
	}

	stored := rs.Clone()
	stored.Name = name
	stored.ZoneName = zone
	stored.ResourceGroup = rg
	stored.RecordType = strings.ToUpper(recordType)

	return stored, nil
}

// GetRecordSet returns the stored record set.
func (m *Mock) GetRecordSet(_ context.Context, rg, zone, recordType, name string) (*driver.RecordSet, error) {
	rs, ok := m.records.Get(recordKey(rg, zone, recordType, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "record set %q not found", name)
	}

	out := rs.Clone()

	return &out, nil
}

// UpdateRecordSet applies a partial update (ttl and/or record properties) to an
// existing record set in one atomic step.
func (m *Mock) UpdateRecordSet(
	_ context.Context, rg, zone, recordType, name string, upd driver.RecordSetUpdate,
) (*driver.RecordSet, error) {
	var out driver.RecordSet

	found, err := m.records.Mutate(recordKey(rg, zone, recordType, name), func(rs *driver.RecordSet) error {
		if len(upd.RecordData) > 0 {
			if verr := validateRecordData(recordType, upd.RecordData); verr != nil {
				return verr
			}

			data := maps.Clone(rs.RecordData)
			if data == nil {
				data = make(map[string]any, len(upd.RecordData))
			}

			for k, v := range upd.RecordData {
				data[k] = memstore.CloneTree(v)
			}

			rs.RecordData = data
		}

		if upd.TTL != nil {
			v := *upd.TTL
			rs.TTL = &v
		}

		out = rs.Clone()

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "record set %q not found", name)
	}

	return &out, nil
}

// DeleteRecordSet removes the stored record set.
func (m *Mock) DeleteRecordSet(ctx context.Context, rg, zone, recordType, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.Network/privateDnsZones/"+recordType, zone, name)

	if !m.records.Delete(recordKey(rg, zone, recordType, name)) {
		return cerrors.Newf(cerrors.NotFound, "record set %q not found", name)
	}

	return nil
}

// ListRecordSets returns every record set under a zone.
func (m *Mock) ListRecordSets(_ context.Context, rg, zone string) ([]driver.RecordSet, error) {
	return m.filterRecords(rg, zone, ""), nil
}

// ListRecordSetsByType returns the zone's record sets of one type.
func (m *Mock) ListRecordSetsByType(_ context.Context, rg, zone, recordType string) ([]driver.RecordSet, error) {
	return m.filterRecords(rg, zone, recordType), nil
}

// filterRecords returns the zone's record sets, optionally filtered by type.
func (m *Mock) filterRecords(rg, zone, recordType string) []driver.RecordSet {
	all := m.records.SortedValues()

	out := make([]driver.RecordSet, 0, len(all))

	for i := range all {
		if !sameZone(all[i].ResourceGroup, all[i].ZoneName, rg, zone) {
			continue
		}

		if recordType != "" && !strings.EqualFold(all[i].RecordType, recordType) {
			continue
		}

		out = append(out, all[i].Clone())
	}

	return out
}

// sameZone reports whether (rg1, zone1) and (rg2, zone2) identify the same zone,
// case-insensitively.
func sameZone(rg1, zone1, rg2, zone2 string) bool {
	return strings.EqualFold(rg1, rg2) && strings.EqualFold(zone1, zone2)
}
