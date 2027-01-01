// Package privatedns provides an in-memory implementation of the Azure Private
// DNS (Microsoft.Network/privateDnsZones) store, plus its virtualNetworkLinks and
// record-set children. All ARM bodies are stored natively (their shape has no
// cross-cloud equivalent), keyed to match ARM addressing.
package privatedns

import (
	"context"
	"maps"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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

	networks Networks // nil stores a link unchecked

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Private DNS mock with the given options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:  writes,
		zones:   memstore.New[driver.PrivateZone](counted),
		links:   memstore.New[driver.VirtualNetworkLink](counted),
		records: memstore.New[driver.RecordSet](counted),
		opts:    opts,
	}
}

// SetNetworks wires the virtual networks in, so that a link to a missing one is
// refused.
func (m *Mock) SetNetworks(n Networks) {
	m.networks = n
}

// zoneKey keys the zone store by (subscription, resourceGroup, zone). ARM names
// are case-insensitive, so the key is lower-cased; the stored body preserves the
// original casing.
func zoneKey(sub, rg, zone string) string {
	return scope.ARMKey(sub, strings.ToLower(rg)+"/"+strings.ToLower(zone))
}

// linkKey keys the link store by (subscription, resourceGroup, zone, link).
func linkKey(sub, rg, zone, name string) string {
	return zoneKey(sub, rg, zone) + "/" + strings.ToLower(name)
}

// recordKey keys the record store by (subscription, resourceGroup, zone, recordType, name).
func recordKey(sub, rg, zone, recordType, name string) string {
	return zoneKey(sub, rg, zone) + "/" + strings.ToUpper(recordType) + "/" + strings.ToLower(name)
}

// sub is the subscription of the call about the zone, see scope.SubscriptionHolding.
func (m *Mock) sub(ctx context.Context, rg, zone string) string {
	return scope.SubscriptionHolding(ctx, m.zones, m.opts.AccountID, strings.ToLower(rg)+"/"+strings.ToLower(zone))
}

// --- zones ---

// CreateOrUpdatePrivateZone stores zone as a full replace and reports whether it
// did not previously exist. On first create it seeds the apex SOA record set.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) CreateOrUpdatePrivateZone(
	ctx context.Context, rg, name string, zone driver.PrivateZone,
) (*driver.PrivateZone, bool, error) {
	sub := m.sub(ctx, rg, name)
	stored, err := newZone(sub, rg, name, &zone)
	if err != nil {
		return nil, false, err
	}

	_, existed := m.zones.Get(zoneKey(sub, rg, name))

	m.zones.Set(zoneKey(sub, rg, name), stored)

	if !existed {
		m.seedSOA(sub, rg, name)
	}

	out := m.withCounts(stored)

	return &out, !existed, nil
}

// CreatePrivateZoneIfAbsent creates a zone with its apex SOA record set, or
// refuses with Aborted when the resource group already has one of that name.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) CreatePrivateZoneIfAbsent(
	ctx context.Context, rg, name string, zone driver.PrivateZone,
) (*driver.PrivateZone, error) {
	sub := m.sub(ctx, rg, name)
	stored, err := newZone(sub, rg, name, &zone)
	if err != nil {
		return nil, err
	}

	// A delete must not run between the zone and its record set.
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.zones.SetIfAbsent(zoneKey(sub, rg, name), stored) {
		return nil, cerrors.Newf(cerrors.Aborted, "private dns zone %q already exists", name)
	}

	m.seedSOA(sub, rg, name)

	out := m.withCounts(stored)

	return &out, nil
}

// newZone builds the zone to store under rg and name, without storing it.
func newZone(sub, rg, name string, zone *driver.PrivateZone) (driver.PrivateZone, error) {
	if name == "" {
		return driver.PrivateZone{}, cerrors.New(cerrors.InvalidArgument, "private dns zone name is required")
	}

	stored := zone.Clone()
	stored.Name = name
	stored.Subscription = sub
	stored.ResourceGroup = rg

	return stored, nil
}

// GetPrivateZone returns the stored zone with its computed counts.
func (m *Mock) GetPrivateZone(ctx context.Context, rg, name string) (*driver.PrivateZone, error) {
	sub := m.sub(ctx, rg, name)
	zone, ok := m.zones.Get(zoneKey(sub, rg, name))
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
	sub := m.sub(ctx, rg, name)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/privateDnsZones", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.zones.Has(zoneKey(sub, rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "private dns zone %q not found", name)
	}

	if !force && m.hasVirtualNetworkLinks(sub, rg, name) {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonCannotDeleteResource,
			"Can not delete resource before nested resources are deleted.")
	}

	// The removal arbitrates concurrent deletes of the same zone: only the
	// caller that actually removed it succeeds; the rest raced a winner.
	if !m.zones.Delete(zoneKey(sub, rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "private dns zone %q not found", name)
	}

	for _, l := range m.links.SortedValues() {
		if sameZone(l.Subscription, l.ResourceGroup, l.ZoneName, sub, rg, name) {
			m.links.Delete(linkKey(l.Subscription, l.ResourceGroup, l.ZoneName, l.Name))
		}
	}

	for _, rs := range m.records.SortedValues() {
		if sameZone(rs.Subscription, rs.ResourceGroup, rs.ZoneName, sub, rg, name) {
			m.records.Delete(recordKey(rs.Subscription, rs.ResourceGroup, rs.ZoneName, rs.RecordType, rs.Name))
		}
	}

	return nil
}

// hasVirtualNetworkLinks reports whether any link still points at the zone.
func (m *Mock) hasVirtualNetworkLinks(sub, rg, name string) bool {
	for _, l := range m.links.SortedValues() {
		if sameZone(l.Subscription, l.ResourceGroup, l.ZoneName, sub, rg, name) {
			return true
		}
	}

	return false
}

// ListPrivateZones returns the zones in rg, or all when rg is empty.
func (m *Mock) ListPrivateZones(ctx context.Context, rg string) ([]driver.PrivateZone, error) {
	all := m.zones.SortedValues()

	out := make([]driver.PrivateZone, 0, len(all))

	for i := range all {
		if rg != "" && !strings.EqualFold(all[i].ResourceGroup, rg) || !scope.Lists(ctx, all[i].Subscription) {
			continue
		}

		out = append(out, m.withCounts(all[i]))
	}

	return out, nil
}

// seedSOA writes the apex SOA record set created alongside a new zone, so
// numberOfRecordSets starts at 1.
func (m *Mock) seedSOA(sub, rg, zone string) {
	ttl := soaSeedTTL
	rs := driver.RecordSet{
		Name:          "@",
		ZoneName:      zone,
		ResourceGroup: rg,
		Subscription:  sub,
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
	m.records.Set(recordKey(sub, rg, zone, driver.RecordTypeSOA, "@"), rs.Clone())
}

// withCounts returns a copy of zone with the numberOf* counts computed from the
// live child stores.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) withCounts(zone driver.PrivateZone) driver.PrivateZone {
	out := zone.Clone()

	for _, l := range m.links.SortedValues() {
		if !sameZone(l.Subscription, l.ResourceGroup, l.ZoneName, zone.Subscription, zone.ResourceGroup, zone.Name) {
			continue
		}

		out.NumberOfVirtualNetworkLinks++

		if l.RegistrationEnabled != nil && *l.RegistrationEnabled {
			out.NumberOfVirtualNetworkLinksWithRegistration++
		}
	}

	for _, rs := range m.records.SortedValues() {
		if sameZone(rs.Subscription, rs.ResourceGroup, rs.ZoneName, zone.Subscription, zone.ResourceGroup, zone.Name) {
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
	sub := m.sub(ctx, rg, zone)
	if err := m.invalidLinkReference(&link); err != nil {
		return nil, false, err
	}

	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "virtual network link name is required")
	}

	// The zone check and the store write are atomic against a concurrent
	// zone delete (see Mock.mu): after this section the zone either still
	// exists with the link under it, or the create is refused NotFound.
	stored, created, err := func() (*driver.VirtualNetworkLink, bool, error) {
		m.mu.Lock()
		defer m.mu.Unlock()

		if !m.zones.Has(zoneKey(sub, rg, zone)) {
			return nil, false, cerrors.Newf(cerrors.NotFound, "private dns zone %q not found", zone)
		}

		storedLink := link.Clone()
		storedLink.Name = name
		storedLink.ZoneName = zone
		storedLink.ResourceGroup = rg
		storedLink.Subscription = sub

		m.linksMu.Lock()
		defer m.linksMu.Unlock()

		if err := m.checkLinkConflict(&storedLink); err != nil {
			return nil, false, err
		}

		_, existed := m.links.Get(linkKey(sub, rg, zone, name))

		m.links.Set(linkKey(sub, rg, zone, name), storedLink)

		out := storedLink.Clone()

		return &out, !existed, nil
	}()
	if err != nil {
		return nil, false, err
	}

	// The referenced network is re-checked after the store, outside the
	// locks: a network deleted while this create was in flight (its delete
	// cascades to its links) either already swept this link — the undo
	// below finds nothing — or is gone now, and the just-stored link is
	// taken back out and the create refused, instead of leaving a link to
	// a dead network behind. A network still present here is deleted only
	// after this store, and that delete's sweep sees the link.
	if refErr := m.invalidLinkReference(&link); refErr != nil {
		m.linksMu.Lock()

		if cur, ok := m.links.Get(linkKey(sub, rg, zone, name)); ok && strings.EqualFold(cur.VirtualNetworkID, link.VirtualNetworkID) {
			m.links.Delete(linkKey(sub, rg, zone, name))
		}

		m.linksMu.Unlock()

		return nil, false, refErr
	}

	return stored, created, nil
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

// checkLinkConflict refuses a link whose network already has another link to a
// zone of that name, or whose network registers its machines in another zone.
func (m *Mock) checkLinkConflict(link *driver.VirtualNetworkLink) error {
	if link.VirtualNetworkID == "" {
		return nil
	}

	key := linkKey(link.Subscription, link.ResourceGroup, link.ZoneName, link.Name)

	all := m.links.SortedValues()
	for i := range all {
		other := &all[i]
		if linkKey(other.Subscription, other.ResourceGroup, other.ZoneName, other.Name) == key ||
			!strings.EqualFold(other.VirtualNetworkID, link.VirtualNetworkID) {
			continue
		}

		// Zones of one name overlap, whatever their group and subscription.
		if strings.EqualFold(other.ZoneName, link.ZoneName) {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonLinkConflict,
				"Virtual network %s is already linked to private DNS zone '%s' by link '%s'.",
				link.VirtualNetworkID, link.ZoneName, other.Name)
		}

		if registers(link) && registers(other) {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonLinkConflict,
				"Virtual network %s can have only one registration zone, and it is already linked to private DNS zone '%s' "+
					"with registration enabled.", link.VirtualNetworkID, other.ZoneName)
		}
	}

	return nil
}

func registers(link *driver.VirtualNetworkLink) bool {
	return link.RegistrationEnabled != nil && *link.RegistrationEnabled
}

// GetVirtualNetworkLink returns the stored link.
func (m *Mock) GetVirtualNetworkLink(ctx context.Context, rg, zone, name string) (*driver.VirtualNetworkLink, error) {
	sub := m.sub(ctx, rg, zone)
	link, ok := m.links.Get(linkKey(sub, rg, zone, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "virtual network link %q not found", name)
	}

	out := link.Clone()

	return &out, nil
}

// UpdateVirtualNetworkLink applies a partial update (tags and/or
// registrationEnabled) to an existing link in one atomic step.
func (m *Mock) UpdateVirtualNetworkLink(
	ctx context.Context, rg, zone, name string, upd driver.VirtualNetworkLinkUpdate,
) (*driver.VirtualNetworkLink, error) {
	sub := m.sub(ctx, rg, zone)
	m.linksMu.Lock()
	defer m.linksMu.Unlock()

	if link, ok := m.links.Get(linkKey(sub, rg, zone, name)); ok && upd.RegistrationEnabled != nil {
		link.RegistrationEnabled = upd.RegistrationEnabled

		if err := m.checkLinkConflict(&link); err != nil {
			return nil, err
		}
	}

	var out driver.VirtualNetworkLink

	found, err := m.links.Mutate(linkKey(sub, rg, zone, name), func(l *driver.VirtualNetworkLink) error {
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

	return &out, nil
}

// DeleteVirtualNetworkLink removes the stored link.
func (m *Mock) DeleteVirtualNetworkLink(ctx context.Context, rg, zone, name string) (err error) {
	sub := m.sub(ctx, rg, zone)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/privateDnsZones/virtualNetworkLinks", zone, name)

	if !m.links.Delete(linkKey(sub, rg, zone, name)) {
		return cerrors.Newf(cerrors.NotFound, "virtual network link %q not found", name)
	}

	return nil
}

// ListVirtualNetworkLinks returns the links under a zone.
func (m *Mock) ListVirtualNetworkLinks(ctx context.Context, rg, zone string) ([]driver.VirtualNetworkLink, error) {
	sub := m.sub(ctx, rg, zone)
	all := m.links.SortedValues()

	out := make([]driver.VirtualNetworkLink, 0, len(all))

	for i := range all {
		if sameZone(all[i].Subscription, all[i].ResourceGroup, all[i].ZoneName, sub, rg, zone) {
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
	ctx context.Context, rg, zone, recordType, name string, rs driver.RecordSet,
) (*driver.RecordSet, bool, error) {
	sub := m.sub(ctx, rg, zone)
	stored, err := m.newRecordSet(sub, rg, zone, recordType, name, &rs)
	if err != nil {
		return nil, false, err
	}

	_, existed := m.records.Get(recordKey(sub, rg, zone, recordType, name))

	m.records.Set(recordKey(sub, rg, zone, recordType, name), stored)

	out := stored.Clone()

	return &out, !existed, nil
}

// CreateRecordSetIfAbsent creates a record set, or refuses with Aborted when
// the zone already has one of that type and name.
//
//nolint:gocritic // hugeParam: value copied defensively.
func (m *Mock) CreateRecordSetIfAbsent(
	ctx context.Context, rg, zone, recordType, name string, rs driver.RecordSet,
) (*driver.RecordSet, error) {
	sub := m.sub(ctx, rg, zone)
	// A delete of the zone must not run between its check and the write.
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, err := m.newRecordSet(sub, rg, zone, recordType, name, &rs)
	if err != nil {
		return nil, err
	}

	if !m.records.SetIfAbsent(recordKey(sub, rg, zone, recordType, name), stored) {
		return nil, cerrors.Newf(cerrors.Aborted, "record set %q already exists", name)
	}

	out := stored.Clone()

	return &out, nil
}

// newRecordSet builds the record set to store under an existing zone, without
// storing it.
func (m *Mock) newRecordSet(sub, rg, zone, recordType, name string, rs *driver.RecordSet) (driver.RecordSet, error) {
	if name == "" {
		return driver.RecordSet{}, cerrors.New(cerrors.InvalidArgument, "record set name is required")
	}

	if !m.zones.Has(zoneKey(sub, rg, zone)) {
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
	stored.Subscription = sub

	return stored, nil
}

// GetRecordSet returns the stored record set.
func (m *Mock) GetRecordSet(ctx context.Context, rg, zone, recordType, name string) (*driver.RecordSet, error) {
	sub := m.sub(ctx, rg, zone)
	rs, ok := m.records.Get(recordKey(sub, rg, zone, recordType, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "record set %q not found", name)
	}

	out := rs.Clone()

	return &out, nil
}

// UpdateRecordSet applies a partial update (ttl and/or record properties) to an
// existing record set in one atomic step.
func (m *Mock) UpdateRecordSet(
	ctx context.Context, rg, zone, recordType, name string, upd driver.RecordSetUpdate,
) (*driver.RecordSet, error) {
	sub := m.sub(ctx, rg, zone)
	var out driver.RecordSet

	found, err := m.records.Mutate(recordKey(sub, rg, zone, recordType, name), func(rs *driver.RecordSet) error {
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
	sub := m.sub(ctx, rg, zone)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/privateDnsZones/"+recordType, zone, name)

	if !m.records.Delete(recordKey(sub, rg, zone, recordType, name)) {
		return cerrors.Newf(cerrors.NotFound, "record set %q not found", name)
	}

	return nil
}

// ListRecordSets returns every record set under a zone.
func (m *Mock) ListRecordSets(ctx context.Context, rg, zone string) ([]driver.RecordSet, error) {
	return m.filterRecords(m.sub(ctx, rg, zone), rg, zone, ""), nil
}

// ListRecordSetsByType returns the zone's record sets of one type.
func (m *Mock) ListRecordSetsByType(ctx context.Context, rg, zone, recordType string) ([]driver.RecordSet, error) {
	return m.filterRecords(m.sub(ctx, rg, zone), rg, zone, recordType), nil
}

// filterRecords returns the zone's record sets, optionally filtered by type.
func (m *Mock) filterRecords(sub, rg, zone, recordType string) []driver.RecordSet {
	all := m.records.SortedValues()

	out := make([]driver.RecordSet, 0, len(all))

	for i := range all {
		if !sameZone(all[i].Subscription, all[i].ResourceGroup, all[i].ZoneName, sub, rg, zone) {
			continue
		}

		if recordType != "" && !strings.EqualFold(all[i].RecordType, recordType) {
			continue
		}

		out = append(out, all[i].Clone())
	}

	return out
}

// sameZone reports whether two (subscription, resourceGroup, zone) triples
// identify the same zone, case-insensitively.
func sameZone(sub1, rg1, zone1, sub2, rg2, zone2 string) bool {
	return strings.EqualFold(sub1, sub2) && strings.EqualFold(rg1, rg2) && strings.EqualFold(zone1, zone2)
}
