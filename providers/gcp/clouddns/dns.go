// Package clouddns provides an in-memory mock implementation of GCP Cloud DNS.
package clouddns

import (
	"context"
	"maps"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time checks that Mock implements driver.DNS and the GCP extras.
var (
	_ driver.DNS       = (*Mock)(nil)
	_ driver.GCPExtras = (*Mock)(nil)
)

// Mock is an in-memory mock implementation of the GCP Cloud DNS service.
type Mock struct {
	zones        *memstore.Store[driver.ZoneInfo]
	records      *memstore.Store[driver.RecordInfo]
	healthChecks *memstore.Store[driver.HealthCheckInfo]
	opts         *config.Options

	// recMu guards the record sets as a whole: a change's check and writes,
	// DeleteZone's empty check and delete, and every single record write
	// hold it, so readers never see half a change.
	recMu sync.RWMutex

	// extMu serializes the check-then-write spans of the GCP-only extras
	// (policies, response policies, rules, changes).
	extMu            sync.Mutex
	policies         *memstore.Store[driver.GCPPolicy]
	responsePolicies *memstore.Store[driver.GCPResponsePolicy]
	rules            *memstore.Store[driver.GCPResponsePolicyRule]
	changes          *memstore.Store[[]driver.GCPChange]

	// ops holds the managed zone operations.
	ops opdriver.Store
	// zoneLogs lets one caller at a time change a zone's operation log.
	zoneLogs idempotency.Keys

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Cloud DNS mock with the given configuration options. The
// managed zone operations are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:       writes,
		zones:        memstore.New[driver.ZoneInfo](counted),
		records:      memstore.New[driver.RecordInfo](counted),
		healthChecks: memstore.New[driver.HealthCheckInfo](counted),
		opts:         opts,

		policies:         memstore.New[driver.GCPPolicy](counted),
		responsePolicies: memstore.New[driver.GCPResponsePolicy](counted),
		rules:            memstore.New[driver.GCPResponsePolicyRule](counted),
		changes:          memstore.New[[]driver.GCPChange](counted),

		ops: ops,
	}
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

// cloneDNSSEC deep-copies a DNSSEC config so the stored zone does not alias the
// caller's value. Returns nil for a nil input.
func cloneDNSSEC(in *driver.DNSSECConfig) *driver.DNSSECConfig {
	if in == nil {
		return nil
	}

	out := &driver.DNSSECConfig{State: in.State, NonExistence: in.NonExistence}
	if in.DefaultKeySpecs != nil {
		out.DefaultKeySpecs = append([]driver.DNSKeySpec(nil), in.DefaultKeySpecs...)
	}

	return out
}

// cloneNetworks copies a visibility-network slice so the stored zone does not
// alias the caller's slice. Returns nil for a nil input.
func cloneNetworks(in []driver.VisibilityNetwork) []driver.VisibilityNetwork {
	if in == nil {
		return nil
	}

	return append([]driver.VisibilityNetwork(nil), in...)
}

// mergeNetworks, mergeForwarding, mergePeering and mergeLogging keep the stored
// value when an update omits the field (nil). A non-nil but empty value clears
// it.
func mergeNetworks(existing, incoming []driver.VisibilityNetwork) []driver.VisibilityNetwork {
	if incoming == nil {
		return existing
	}

	return cloneNetworks(incoming)
}

func mergeForwarding(existing, incoming *driver.ForwardingConfig) *driver.ForwardingConfig {
	if incoming == nil {
		return existing
	}

	return cloneForwarding(incoming)
}

func cloneForwarding(in *driver.ForwardingConfig) *driver.ForwardingConfig {
	if in == nil || len(in.TargetNameServers) == 0 {
		return nil
	}

	return &driver.ForwardingConfig{TargetNameServers: append([]driver.ForwardingTarget(nil), in.TargetNameServers...)}
}

func mergePeering(existing, incoming *driver.PeeringConfig) *driver.PeeringConfig {
	if incoming == nil {
		return existing
	}

	return clonePeering(incoming)
}

func clonePeering(in *driver.PeeringConfig) *driver.PeeringConfig {
	if in == nil || in.TargetNetworkURL == "" {
		return nil
	}

	out := *in

	return &out
}

func mergeLogging(existing, incoming *driver.CloudLoggingConfig) *driver.CloudLoggingConfig {
	if incoming == nil {
		return existing
	}

	out := *incoming

	return &out
}

// CreateZone creates a new Cloud DNS managed zone.
func (m *Mock) CreateZone(_ context.Context, cfg driver.ZoneConfig) (*driver.ZoneInfo, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "zone name is required")
	}

	if err := checkPrivateConfig(cfg.Private, cfg.ForwardingConfig, cfg.PeeringConfig); err != nil {
		return nil, err
	}

	if err := validateDNSSEC(cfg.DNSSECConfig); err != nil {
		return nil, err
	}

	// Managed-zone names are unique within a project. Reject a duplicate in the
	// same project (the wire always carries one); the portable API, which
	// creates with a zero scope, is unaffected.
	if cfg.Scope.Project != "" {
		existing := m.zones.SortedValues()
		for i := range existing {
			if existing[i].Name == cfg.Name && existing[i].Scope.Project == cfg.Scope.Project {
				return nil, cerrors.Newf(cerrors.AlreadyExists,
					"managed zone %q already exists in project %q", cfg.Name, cfg.Scope.Project)
			}
		}
	}

	id := idgen.GenerateID("zone-")

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	zone := driver.ZoneInfo{
		ID:                 id,
		Name:               cfg.Name,
		Private:            cfg.Private,
		RecordCount:        0,
		DNSName:            cfg.DNSName,
		Tags:               tags,
		Scope:              cfg.Scope,
		DNSSECConfig:       cloneDNSSEC(cfg.DNSSECConfig),
		VisibilityNetworks: cloneNetworks(cfg.VisibilityNetworks),
		ForwardingConfig:   cloneForwarding(cfg.ForwardingConfig),
		PeeringConfig:      clonePeering(cfg.PeeringConfig),
		CloudLoggingConfig: mergeLogging(nil, cfg.CloudLoggingConfig),
		CreatedAt:          m.opts.Clock.Now().UTC(),
	}

	m.zones.Set(id, zone)

	result := zone

	return &result, nil
}

// DeleteZone deletes a Cloud DNS managed zone by ID. Like Cloud DNS it refuses
// a zone that still holds a record set besides the apex SOA and NS ones
// (containerNotEmpty), and deletes those with the zone.
func (m *Mock) DeleteZone(ctx context.Context, id string) error {
	release := m.zoneLogs.HoldKeys(ctx, id)
	defer release()

	if err := m.removeZone(id); err != nil {
		return err
	}

	return m.deleteZoneOperations(ctx, id)
}

// removeZone drops an empty zone with its apex record sets and changes.
func (m *Mock) removeZone(id string) error {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	zone, ok := m.zones.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "managed zone %q not found", id)
	}

	records := m.records.Filter(func(_ string, r driver.RecordInfo) bool { return r.ZoneID == id })

	for key := range records {
		if !isApexRecordSet(&zone, records[key].Name, records[key].Type) {
			return cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonZoneNotEmpty,
				"the managed zone still has user-created record sets and cannot be deleted")
		}
	}

	m.zones.Delete(id)
	m.changes.Delete(id)

	for key := range records {
		m.records.Delete(key)
	}

	return nil
}

// isApexRecordSet reports whether name and rtype are the zone's apex SOA or NS
// record set, which Cloud DNS creates with the zone.
func isApexRecordSet(zone *driver.ZoneInfo, name, rtype string) bool {
	return name == zoneDNSName(zone) && (rtype == typeSOA || rtype == typeNS)
}

// zoneDNSName is the zone's DNS suffix: DNSName, else the tag snapshots taken
// before DNSName carry, else the name.
func zoneDNSName(zone *driver.ZoneInfo) string {
	if zone.DNSName != "" {
		return zone.DNSName
	}

	if v := zone.Tags[driver.GCPDNSNameTag]; v != "" {
		return v
	}

	return zone.Name
}

// GetZone retrieves a Cloud DNS managed zone by ID.
func (m *Mock) GetZone(_ context.Context, id string) (*driver.ZoneInfo, error) {
	zone, ok := m.zones.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", id)
	}

	result := zone

	return &result, nil
}

// ListZones returns the Cloud DNS managed zones visible under filter.
func (m *Mock) ListZones(_ context.Context, filter scope.Scope) ([]driver.ZoneInfo, error) {
	all := m.zones.SortedValues()

	zones := make([]driver.ZoneInfo, 0, len(all))

	for i := range all {
		if !all[i].Scope.Matches(filter) {
			continue
		}

		zones = append(zones, all[i])
	}

	return zones, nil
}

// UpdateZone applies the mutable fields (tags, scope) of an existing zone,
// mirroring CreateOrUpdate-on-existing. It matches the zone by name.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateZone(_ context.Context, cfg driver.ZoneConfig) (*driver.ZoneInfo, error) {
	for _, z := range m.zones.SortedValues() {
		// Match on name AND scope: the same zone name can exist in different
		// projects, and an update must not reach across into another.
		if z.Name != cfg.Name || !z.Scope.Matches(cfg.Scope) {
			continue
		}

		// A field the update leaves out keeps its stored value, so the check is
		// on the zone as it will be.
		forwarding := mergeForwarding(z.ForwardingConfig, cfg.ForwardingConfig)
		peering := mergePeering(z.PeeringConfig, cfg.PeeringConfig)

		if err := checkPrivateConfig(z.Private, forwarding, peering); err != nil {
			return nil, err
		}

		dnssec := mergeDNSSEC(z.DNSSECConfig, cfg.DNSSECConfig)
		if cfg.ReplaceDNSSEC && cfg.DNSSECConfig != nil {
			dnssec = replaceDNSSEC(cfg.DNSSECConfig)
		}

		if err := checkDNSSECUpdate(z.DNSSECConfig, dnssec); err != nil {
			return nil, err
		}

		if cfg.Tags != nil {
			z.Tags = maps.Clone(cfg.Tags)
		}

		if !cfg.Scope.IsZero() {
			z.Scope = cfg.Scope
		}

		// Preserve the GCP-only zone config across a patch that omits it; a patch
		// that carries it replaces the stored value.
		z.DNSSECConfig = dnssec
		z.VisibilityNetworks = mergeNetworks(z.VisibilityNetworks, cfg.VisibilityNetworks)

		z.ForwardingConfig = forwarding
		z.PeeringConfig = peering
		z.CloudLoggingConfig = mergeLogging(z.CloudLoggingConfig, cfg.CloudLoggingConfig)

		m.zones.Set(z.ID, z)

		result := z

		return &result, nil
	}

	return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", cfg.Name)
}

// CreateRecord creates a new resource record set in the specified managed zone.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateRecord(_ context.Context, cfg driver.RecordConfig) (*driver.RecordInfo, error) {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	return m.createRecord(&cfg)
}

// createRecord is CreateRecord for a caller that holds recMu.
func (m *Mock) createRecord(cfg *driver.RecordConfig) (*driver.RecordInfo, error) {
	if _, ok := m.zones.Get(cfg.ZoneID); !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", cfg.ZoneID)
	}

	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "record name is required")
	}

	if cfg.Type == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "record type is required")
	}

	if err := m.ValidateRecordSet(cfg); err != nil {
		return nil, err
	}

	key := recordKey(cfg.ZoneID, cfg.Name, cfg.Type, cfg.SetID)

	values := make([]string, len(cfg.Values))
	copy(values, cfg.Values)

	var weight *int

	if cfg.Weight != nil {
		w := *cfg.Weight
		weight = &w
	}

	rec := driver.RecordInfo{
		ZoneID:        cfg.ZoneID,
		Name:          cfg.Name,
		Type:          cfg.Type,
		TTL:           cfg.TTL,
		Values:        values,
		Weight:        weight,
		SetID:         cfg.SetID,
		RoutingPolicy: cloneRouting(cfg.RoutingPolicy),
	}

	// SetIfAbsent makes the existence-check-then-create a single atomic
	// operation under the store's lock, so two concurrent CreateRecord calls
	// racing on the same key can never both succeed (a Has-then-Set pair
	// would let both callers observe "absent" before either writes).
	if !m.records.SetIfAbsent(key, rec) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "resource record set %q of type %q already exists", cfg.Name, cfg.Type)
	}

	// Update zone record count.
	m.zones.Update(cfg.ZoneID, func(z driver.ZoneInfo) driver.ZoneInfo {
		z.RecordCount++
		return z
	})

	result := rec

	return &result, nil
}

// DeleteRecord deletes a resource record set from the specified managed zone.
func (m *Mock) DeleteRecord(_ context.Context, zoneID, name, recordType string) error {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	return m.deleteRecord(zoneID, name, recordType)
}

// deleteRecord is DeleteRecord for a caller that holds recMu.
func (m *Mock) deleteRecord(zoneID, name, recordType string) error {
	if _, ok := m.zones.Get(zoneID); !ok {
		return cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	key := recordKey(zoneID, name, recordType, "")

	// Try without set ID first. If not found, search for any matching record with a set ID.
	if m.records.Delete(key) {
		m.zones.Update(zoneID, func(z driver.ZoneInfo) driver.ZoneInfo {
			z.RecordCount--
			return z
		})

		return nil
	}

	// Search for weighted records with a set ID.
	prefix := zoneID + ":" + name + ":" + recordType + ":"
	all := m.records.All()
	deleted := 0

	for k := range all {
		if strings.HasPrefix(k, prefix) {
			m.records.Delete(k)

			deleted++
		}
	}

	if deleted == 0 {
		return cerrors.Newf(cerrors.NotFound, "resource record set %q of type %q not found", name, recordType)
	}

	m.zones.Update(zoneID, func(z driver.ZoneInfo) driver.ZoneInfo {
		z.RecordCount -= deleted
		return z
	})

	return nil
}

// GetRecord retrieves a resource record set from the specified managed zone.
func (m *Mock) GetRecord(_ context.Context, zoneID, name, recordType string) (*driver.RecordInfo, error) {
	m.recMu.RLock()
	defer m.recMu.RUnlock()

	return m.getRecord(zoneID, name, recordType)
}

// getRecord is GetRecord for a caller that holds recMu.
func (m *Mock) getRecord(zoneID, name, recordType string) (*driver.RecordInfo, error) {
	if _, ok := m.zones.Get(zoneID); !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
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
	for _, r := range m.records.SortedValues() {
		if r.ZoneID == zoneID && r.Name == name && r.Type == recordType && r.SetID != "" {
			result := r
			return &result, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "resource record set %q of type %q not found", name, recordType)
}

// ListRecords returns all resource record sets for the specified managed zone.
func (m *Mock) ListRecords(_ context.Context, zoneID string) ([]driver.RecordInfo, error) {
	m.recMu.RLock()
	defer m.recMu.RUnlock()

	if _, ok := m.zones.Get(zoneID); !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	// SortedValues gives a stable order keyed by zoneID:name:type[:setID];
	// filter to this zone in that order so ListRecords is deterministic
	// (map iteration order must never reach the wire, see #259).
	all := m.records.SortedValues()

	records := make([]driver.RecordInfo, 0, len(all))
	for _, rec := range all {
		if rec.ZoneID == zoneID {
			records = append(records, rec)
		}
	}

	return records, nil
}

// UpdateRecord updates an existing resource record set in the specified managed zone.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateRecord(_ context.Context, cfg driver.RecordConfig) (*driver.RecordInfo, error) {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	if _, ok := m.zones.Get(cfg.ZoneID); !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", cfg.ZoneID)
	}

	if err := m.ValidateRecordSet(&cfg); err != nil {
		return nil, err
	}

	key := recordKey(cfg.ZoneID, cfg.Name, cfg.Type, cfg.SetID)

	values := make([]string, len(cfg.Values))
	copy(values, cfg.Values)

	var weight *int

	if cfg.Weight != nil {
		w := *cfg.Weight
		weight = &w
	}

	rec := driver.RecordInfo{
		ZoneID:        cfg.ZoneID,
		Name:          cfg.Name,
		Type:          cfg.Type,
		TTL:           cfg.TTL,
		Values:        values,
		Weight:        weight,
		SetID:         cfg.SetID,
		RoutingPolicy: cloneRouting(cfg.RoutingPolicy),
	}

	// Update replaces the value only if the key still exists, all under the
	// store's lock: a Get-then-Set pair could let a concurrent DeleteRecord
	// land in between, silently resurrecting a record the caller just deleted.
	if !m.records.Update(key, func(driver.RecordInfo) driver.RecordInfo { return rec }) {
		return nil, cerrors.Newf(cerrors.NotFound, "resource record set %q of type %q not found", cfg.Name, cfg.Type)
	}

	result := rec

	return &result, nil
}
