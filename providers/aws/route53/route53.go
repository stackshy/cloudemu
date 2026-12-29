// Package route53 provides an in-memory mock implementation of AWS Route 53.
package route53

import (
	"context"
	"crypto/rand"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The driver interfaces Mock implements.
var (
	_ driver.DNS                = (*Mock)(nil)
	_ driver.ChangeTracker      = (*Mock)(nil)
	_ driver.ZoneCommentUpdater = (*Mock)(nil)
	_ driver.Route53Tagger      = (*Mock)(nil)
	_ driver.VPCAssociator      = (*Mock)(nil)
)

// Mock is an in-memory mock implementation of the AWS Route 53 DNS service.
type Mock struct {
	zones        *memstore.Store[driver.ZoneInfo]
	records      *memstore.Store[driver.RecordInfo]
	healthChecks *memstore.Store[driver.HealthCheckInfo]
	opts         *config.Options

	// createMu makes CreateZone's CallerReference check and the zone insert
	// one atomic step, so concurrent creates sharing a CallerReference yield
	// exactly one zone and HostedZoneAlreadyExists for the rest.
	createMu sync.Mutex

	// recMu guards the record sets as a whole: a change batch's check and
	// writes, DeleteZone's empty check and delete, and every single record
	// write hold it, so readers never see half a batch.
	recMu sync.RWMutex

	tagsMu   sync.Mutex
	tagsByID map[string]map[string]string // ResourceId -> tags
}

// New creates a new Route 53 mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		zones:        memstore.New[driver.ZoneInfo](),
		records:      memstore.New[driver.RecordInfo](),
		healthChecks: memstore.New[driver.HealthCheckInfo](),
		opts:         opts,
		tagsByID:     map[string]map[string]string{},
	}
}

// ChangeResourceTags applies tag additions and key removals to a Route 53
// resource (hosted zone or health check) identified by ID.
func (m *Mock) ChangeResourceTags(_ context.Context, resourceID string, add map[string]string, remove []string) error {
	m.tagsMu.Lock()
	defer m.tagsMu.Unlock()

	if m.tagsByID[resourceID] == nil {
		m.tagsByID[resourceID] = map[string]string{}
	}

	for k, v := range add {
		m.tagsByID[resourceID][k] = v
	}

	for _, k := range remove {
		delete(m.tagsByID[resourceID], k)
	}

	m.syncZoneTags(resourceID)

	return nil
}

// syncZoneTags mirrors a hosted zone's authoritative tag store (tagsByID, the
// target of ChangeTagsForResource / the Resource Groups Tagging API) onto the
// zone's own Tags field, which discovery (ListZones) reads. Without this the
// two stores drift. A tag applied via the tagging API would be invisible to
// Resource Explorer / GetResources. A no-op when resourceID is not a zone (the
// same tag API also addresses health checks). Callers hold m.tagsMu.
func (m *Mock) syncZoneTags(resourceID string) {
	if _, ok := m.zones.Get(resourceID); !ok {
		return
	}

	tags := make(map[string]string, len(m.tagsByID[resourceID]))
	for k, v := range m.tagsByID[resourceID] {
		tags[k] = v
	}

	m.zones.Update(resourceID, func(z driver.ZoneInfo) driver.ZoneInfo {
		z.Tags = tags

		return z
	})
}

// ListResourceTags returns the tags on a Route 53 resource by ID.
func (m *Mock) ListResourceTags(_ context.Context, resourceID string) (map[string]string, error) {
	m.tagsMu.Lock()
	defer m.tagsMu.Unlock()

	out := make(map[string]string, len(m.tagsByID[resourceID]))
	for k, v := range m.tagsByID[resourceID] {
		out[k] = v
	}

	return out, nil
}

// recordKey builds the key used to store a record in the memstore.
// For weighted records (non-empty SetID), the SetID is appended.
func recordKey(zoneID, name, recordType, setID string) string {
	key := zoneID + ":" + name + ":" + recordType

	if setID != "" {
		key += ":" + setID
	}

	return key
}

// hostedZoneIDLen is the number of random characters after the "Z" prefix in an
// opaque Route 53 hosted-zone id (e.g. Z1D633PJN98FT9).
const hostedZoneIDLen = 13

// hostedZoneIDAlphabet is the uppercase-alphanumeric set real Route 53
// hosted-zone ids draw from.
const hostedZoneIDAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// newHostedZoneID returns an opaque uppercase hosted-zone id in Route 53's real
// shape ("Z" + random uppercase alphanumerics), not a sequential "zone-N" that
// breaks ARN construction and id pattern matching.
func newHostedZoneID() string {
	buf := make([]byte, hostedZoneIDLen)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failing is not something the mock can recover from
		// meaningfully; fall back to the monotonic generator so ids stay unique.
		return "Z" + strings.ToUpper(idgen.GenerateID(""))
	}

	for i := range buf {
		buf[i] = hostedZoneIDAlphabet[int(buf[i])%len(hostedZoneIDAlphabet)]
	}

	return "Z" + string(buf)
}

// CreateZone creates a new DNS hosted zone. A CallerReference already carried
// by an existing zone is rejected as HostedZoneAlreadyExists: real Route 53
// treats a reused CallerReference as a retry of that create and reports the
// conflict rather than minting a second zone.
func (m *Mock) CreateZone(_ context.Context, cfg driver.ZoneConfig) (*driver.ZoneInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "zone name is required")
	}

	if err := validateZoneName(cfg.Name); err != nil {
		return nil, err
	}

	m.createMu.Lock()
	defer m.createMu.Unlock()

	if m.callerReferenceInUse(cfg.CallerReference) {
		return nil, errors.Newf(errors.AlreadyExists,
			"a hosted zone with caller reference %q already exists", cfg.CallerReference)
	}

	id := newHostedZoneID()

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	zone := driver.ZoneInfo{
		ID:              id,
		Name:            cfg.Name,
		Private:         cfg.Private,
		RecordCount:     0,
		Tags:            tags,
		CallerReference: cfg.CallerReference,
		Comment:         cfg.Comment,
		VPCs:            copyVPCs(cfg.VPCs),
		Scope:           cfg.Scope,
	}

	m.zones.Set(id, zone)
	m.seedZoneTags(id, tags)

	result := zone

	return &result, nil
}

// seedZoneTags copies a zone's create-time tags into the authoritative tag
// store (tagsByID) so they and tags added later via ChangeTagsForResource / the
// Resource Groups Tagging API share one source of truth (see syncZoneTags).
func (m *Mock) seedZoneTags(id string, tags map[string]string) {
	if len(tags) == 0 {
		return
	}

	seeded := make(map[string]string, len(tags))
	for k, v := range tags {
		seeded[k] = v
	}

	m.tagsMu.Lock()
	defer m.tagsMu.Unlock()

	m.tagsByID[id] = seeded
}

// callerReferenceInUse reports whether any live zone was created with ref. The
// zones themselves are the source of truth, so the check survives snapshot
// restore and frees the reference once its zone is deleted. An empty ref (the
// in-process driver API does not require one) never collides.
func (m *Mock) callerReferenceInUse(ref string) bool {
	if ref == "" {
		return false
	}

	return len(m.zones.Filter(func(_ string, z driver.ZoneInfo) bool {
		return z.CallerReference == ref
	})) > 0
}

// DeleteZone deletes a DNS hosted zone by ID. Like Route 53 it refuses a zone
// that holds any record set besides the apex SOA and NS ones
// (HostedZoneNotEmpty), and deletes those with the zone.
func (m *Mock) DeleteZone(_ context.Context, id string) error {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	zone, ok := m.zones.Get(id)
	if !ok {
		return errors.Newf(errors.NotFound, "zone %q not found", id)
	}

	records := m.records.Filter(func(_ string, r driver.RecordInfo) bool { return r.ZoneID == id })

	for key := range records {
		if name, rtype := records[key].Name, records[key].Type; !sameDNSName(name, zone.Name) || (rtype != typeSOA && rtype != typeNS) {
			return errors.Newf(errors.FailedPrecondition,
				"The hosted zone contains resource records that are not SOA or NS records, or a custom NS record: %s", name)
		}
	}

	m.zones.Delete(id)

	for key := range records {
		m.records.Delete(key)
	}

	return nil
}

// GetZone retrieves a DNS hosted zone by ID.
func (m *Mock) GetZone(_ context.Context, id string) (*driver.ZoneInfo, error) {
	zone, ok := m.zones.Get(id)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "zone %q not found", id)
	}

	result := zone
	result.VPCs = copyVPCs(zone.VPCs)

	return &result, nil
}

// ListZones returns all DNS hosted zones matching the scope filter. Route 53
// hosted zones are account-global, so zones are created unscoped and a zero
// filter (the AWS default) returns everything.
func (m *Mock) ListZones(_ context.Context, filter scope.Scope) ([]driver.ZoneInfo, error) {
	all := m.zones.SortedValues()

	zones := make([]driver.ZoneInfo, 0, len(all))
	for _, z := range all {
		if !z.Scope.Matches(filter) {
			continue
		}
		zones = append(zones, z)
	}

	return zones, nil
}

// ListZonesByVPC returns the private zones associated with a VPC.
func (m *Mock) ListZonesByVPC(_ context.Context, vpc driver.VPCAssociation) ([]driver.ZoneInfo, error) {
	if vpc.VPCID == "" || vpc.VPCRegion == "" {
		return nil, errors.New(errors.InvalidArgument, "vpcid and vpcregion are required")
	}

	zones := m.zones.SortedValues()

	return slices.DeleteFunc(zones, func(z driver.ZoneInfo) bool { return !slices.Contains(z.VPCs, vpc) }), nil
}

// UpdateZone applies the mutable fields (tags, scope) of an existing hosted
// zone, matching the zone by name, ARM CreateOrUpdate-on-existing semantics.
func (m *Mock) UpdateZone(_ context.Context, cfg driver.ZoneConfig) (*driver.ZoneInfo, error) {
	var (
		id    string
		found bool
	)

	for zid, z := range m.zones.All() {
		if z.Name == cfg.Name {
			id = zid
			found = true

			break
		}
	}

	if !found {
		return nil, errors.Newf(errors.NotFound, "zone %q not found", cfg.Name)
	}

	m.zones.Update(id, func(z driver.ZoneInfo) driver.ZoneInfo {
		if cfg.Tags != nil {
			z.Tags = maps.Clone(cfg.Tags)
		}
		if !cfg.Scope.IsZero() {
			z.Scope = cfg.Scope
		}

		return z
	})

	updated, _ := m.zones.Get(id)
	result := updated

	return &result, nil
}

// UpdateZoneComment updates a hosted zone's Comment by id, the AWS-only
// UpdateHostedZoneComment operation, addressed by id rather than name (unlike
// UpdateZone's ARM-style match-by-name). The server package picks this method
// up via an optional interface assertion, the same pattern DeleteRecordSet
// uses for its AWS-only SetIdentifier-addressed delete.
func (m *Mock) UpdateZoneComment(_ context.Context, id, comment string) (*driver.ZoneInfo, error) {
	if _, ok := m.zones.Get(id); !ok {
		return nil, errors.Newf(errors.NotFound, "zone %q not found", id)
	}

	m.zones.Update(id, func(z driver.ZoneInfo) driver.ZoneInfo {
		z.Comment = comment
		return z
	})

	updated, _ := m.zones.Get(id)
	result := updated

	return &result, nil
}

// AssociateVPC adds an Amazon VPC to a private hosted zone's association list.
// It is idempotent: associating an already-associated VPC is a no-op. A public
// zone has no VPCs. This is the AWS-only private-hosted-zone VPC-association
// extension; other DNS providers don't implement it.
func (m *Mock) AssociateVPC(_ context.Context, zoneID string, vpc driver.VPCAssociation) error {
	return m.updateVPCs(zoneID, func(z *driver.ZoneInfo) ([]driver.VPCAssociation, error) {
		if !z.Private {
			return nil, errors.NewReason(errors.InvalidArgument, "PublicZoneVPCAssociation",
				"You're trying to associate a VPC with a public hosted zone. "+
					"Amazon Route 53 doesn't support associating a VPC with a public hosted zone.")
		}

		if slices.Contains(z.VPCs, vpc) {
			return z.VPCs, nil
		}

		return append(copyVPCs(z.VPCs), vpc), nil
	})
}

// DisassociateVPC removes an Amazon VPC from a private hosted zone's association
// list. The VPC must be associated, and a private zone keeps its last one.
func (m *Mock) DisassociateVPC(_ context.Context, zoneID string, vpc driver.VPCAssociation) error {
	return m.updateVPCs(zoneID, func(z *driver.ZoneInfo) ([]driver.VPCAssociation, error) {
		if !slices.Contains(z.VPCs, vpc) {
			return nil, errors.NewReason(errors.NotFound, "VPCAssociationNotFound",
				"The specified VPC and hosted zone are not currently associated.")
		}

		if len(z.VPCs) == 1 {
			return nil, errors.NewReason(errors.InvalidArgument, "LastVPCAssociation",
				"The VPC that you're trying to disassociate from the private hosted zone is the last VPC "+
					"that is associated with the hosted zone. Amazon Route 53 doesn't support disassociating "+
					"the last VPC from a hosted zone.")
		}

		return slices.DeleteFunc(copyVPCs(z.VPCs), func(v driver.VPCAssociation) bool { return v == vpc }), nil
	})
}

// updateVPCs replaces a zone's association list with what change returns, in
// one step, so that two calls cannot both remove the last VPC but one.
func (m *Mock) updateVPCs(zoneID string, change func(z *driver.ZoneInfo) ([]driver.VPCAssociation, error)) error {
	var refused error

	found := m.zones.Update(zoneID, func(z driver.ZoneInfo) driver.ZoneInfo {
		vpcs, err := change(&z)
		if err != nil {
			refused = err
			return z
		}

		z.VPCs = vpcs

		return z
	})
	if !found {
		return errors.Newf(errors.NotFound, "zone %q not found", zoneID)
	}

	return refused
}

// copyVPCs returns a detached copy of a VPC-association slice so a stored zone
// never aliases caller memory (and vice versa).
func copyVPCs(vpcs []driver.VPCAssociation) []driver.VPCAssociation {
	if len(vpcs) == 0 {
		return nil
	}

	out := make([]driver.VPCAssociation, len(vpcs))
	copy(out, vpcs)

	return out
}

// CreateRecord creates a new DNS record in the specified zone.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateRecord(_ context.Context, cfg driver.RecordConfig) (*driver.RecordInfo, error) {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	zone, ok := m.zones.Get(cfg.ZoneID)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "zone %q not found", cfg.ZoneID)
	}

	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "record name is required")
	}

	if cfg.Type == "" {
		return nil, errors.New(errors.InvalidArgument, "record type is required")
	}

	if err := driver.ValidateAddresses(cfg.Type, cfg.Values); err != nil {
		return nil, err
	}

	key := recordKey(cfg.ZoneID, cfg.Name, cfg.Type, cfg.SetID)

	if m.records.Has(key) {
		return nil, errors.Newf(errors.AlreadyExists, "record %q already exists in zone %q", cfg.Name, cfg.ZoneID)
	}

	b := m.newBatch(cfg.ZoneID)
	b.present[foldKey(cfg.Name, cfg.Type, cfg.SetID)] = true

	if err := b.checkCNAME(zone.Name, []driver.RecordChange{{Action: driver.RecordCreate, Record: cfg}}); err != nil {
		return nil, err
	}

	rec := recordFromConfig(cfg)

	m.records.Set(key, rec)

	// Update zone record count.
	m.zones.Update(cfg.ZoneID, func(z driver.ZoneInfo) driver.ZoneInfo {
		z.RecordCount++
		return z
	})

	result := rec

	return &result, nil
}

// DeleteRecord deletes a DNS record from the specified zone. It targets the
// record set with no SetIdentifier (a simple, non-routing record); routing
// record sets are addressed by SetIdentifier via DeleteRecordSet.
func (m *Mock) DeleteRecord(ctx context.Context, zoneID, name, recordType string) error {
	return m.DeleteRecordSet(ctx, zoneID, name, recordType, "")
}

// DeleteRecordSet deletes the single record set identified by
// zoneID+name+type+setID. It never touches sibling record sets that share the
// same name+type but carry a different SetIdentifier. A DELETE of one
// weighted/latency/failover/geo record must leave its siblings intact.
func (m *Mock) DeleteRecordSet(_ context.Context, zoneID, name, recordType, setID string) error {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	if _, ok := m.zones.Get(zoneID); !ok {
		return errors.Newf(errors.NotFound, "zone %q not found", zoneID)
	}

	key := recordKey(zoneID, name, recordType, setID)

	if !m.records.Delete(key) {
		return errors.Newf(errors.NotFound, "record %q of type %q not found in zone %q", name, recordType, zoneID)
	}

	m.zones.Update(zoneID, func(z driver.ZoneInfo) driver.ZoneInfo {
		z.RecordCount--
		return z
	})

	return nil
}

// GetRecord retrieves a DNS record from the specified zone.
func (m *Mock) GetRecord(_ context.Context, zoneID, name, recordType string) (*driver.RecordInfo, error) {
	m.recMu.RLock()
	defer m.recMu.RUnlock()

	if _, ok := m.zones.Get(zoneID); !ok {
		return nil, errors.Newf(errors.NotFound, "zone %q not found", zoneID)
	}

	key := recordKey(zoneID, name, recordType, "")

	rec, ok := m.records.Get(key)
	if ok {
		result := rec
		return &result, nil
	}

	// Search for weighted records (same name+type with a set ID). Iterate in
	// sorted-key order and return the lowest set ID, so a name+type with
	// several weighted records resolves to the same record every call rather
	// than a map-order-random one (#259).
	sorted := m.records.SortedValues()
	for i := range sorted {
		r := &sorted[i]
		if r.ZoneID == zoneID && r.Name == name && r.Type == recordType && r.SetID != "" {
			result := *r
			return &result, nil
		}
	}

	return nil, errors.Newf(errors.NotFound, "record %q of type %q not found in zone %q", name, recordType, zoneID)
}

// ListRecords returns all DNS records for the specified zone.
func (m *Mock) ListRecords(_ context.Context, zoneID string) ([]driver.RecordInfo, error) {
	m.recMu.RLock()
	defer m.recMu.RUnlock()

	if _, ok := m.zones.Get(zoneID); !ok {
		return nil, errors.Newf(errors.NotFound, "zone %q not found", zoneID)
	}

	// SortedValues gives a stable order keyed by zoneID:name:type[:setID];
	// filter to this zone in that order so ListRecords is deterministic
	// (map iteration order must never reach the wire, #259).
	all := m.records.SortedValues()

	records := make([]driver.RecordInfo, 0, len(all))
	for i := range all {
		if all[i].ZoneID == zoneID {
			records = append(records, all[i])
		}
	}

	return records, nil
}

// UpdateRecord updates an existing DNS record in the specified zone.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateRecord(_ context.Context, cfg driver.RecordConfig) (*driver.RecordInfo, error) {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	if _, ok := m.zones.Get(cfg.ZoneID); !ok {
		return nil, errors.Newf(errors.NotFound, "zone %q not found", cfg.ZoneID)
	}

	if err := driver.ValidateAddresses(cfg.Type, cfg.Values); err != nil {
		return nil, err
	}

	key := recordKey(cfg.ZoneID, cfg.Name, cfg.Type, cfg.SetID)

	if _, ok := m.records.Get(key); !ok {
		return nil, errors.Newf(errors.NotFound, "record %q of type %q not found in zone %q", cfg.Name, cfg.Type, cfg.ZoneID)
	}

	rec := recordFromConfig(cfg)

	m.records.Set(key, rec)

	result := rec

	return &result, nil
}

// recordFromConfig builds a stored RecordInfo from a RecordConfig, deep-copying
// the slice and pointer fields so a later caller mutation cannot reach into the
// store.
//
//nolint:gocritic // hugeParam: value copy is intentional to detach from caller.
func recordFromConfig(cfg driver.RecordConfig) driver.RecordInfo {
	values := make([]string, len(cfg.Values))
	copy(values, cfg.Values)

	return driver.RecordInfo{
		ZoneID:           cfg.ZoneID,
		Name:             cfg.Name,
		Type:             cfg.Type,
		TTL:              cfg.TTL,
		Values:           values,
		Weight:           copyWeight(cfg.Weight),
		SetID:            cfg.SetID,
		Failover:         cfg.Failover,
		Region:           cfg.Region,
		HealthCheckID:    cfg.HealthCheckID,
		MultiValueAnswer: copyBool(cfg.MultiValueAnswer),
		GeoLocation:      copyGeo(cfg.GeoLocation),
		AliasTarget:      copyAlias(cfg.AliasTarget),
	}
}

// copyWeight creates a copy of a weight pointer.
func copyWeight(w *int) *int {
	if w == nil {
		return nil
	}

	v := *w

	return &v
}

// copyBool copies a *bool so stored records don't alias caller memory.
func copyBool(b *bool) *bool {
	if b == nil {
		return nil
	}

	v := *b

	return &v
}

// copyGeo copies a *GeoLocation so stored records don't alias caller memory.
func copyGeo(g *driver.GeoLocation) *driver.GeoLocation {
	if g == nil {
		return nil
	}

	v := *g

	return &v
}

// copyAlias copies a *AliasTarget so stored records don't alias caller memory.
func copyAlias(a *driver.AliasTarget) *driver.AliasTarget {
	if a == nil {
		return nil
	}

	v := *a

	return &v
}
