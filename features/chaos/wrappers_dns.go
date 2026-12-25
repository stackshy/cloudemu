package chaos

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// chaosDNS wraps a DNS driver. Hot-path: zone and record CRUD.
// Health checks delegate through.
type chaosDNS struct {
	dnsdriver.DNS
	engine *Engine
}

// WrapDNS returns a DNS driver that consults engine on zone and record calls.
// The GCP Cloud DNS extras and the Route 53 change records of inner stay
// available on the result.
func WrapDNS(inner dnsdriver.DNS, engine *Engine) dnsdriver.DNS {
	wrapped := &chaosDNS{DNS: inner, engine: engine}

	switch x := inner.(type) {
	case dnsdriver.GCPExtras:
		return &chaosGCPDNS{chaosDNS: wrapped, GCPExtras: x}
	case changeTracker:
		return &chaosRoute53DNS{chaosDNS: wrapped, changeTracker: x}
	default:
		return wrapped
	}
}

// changeTracker issues the change records of the Route 53 driver. Without it
// the handler has no id or submit time for its replies.
type changeTracker interface {
	NewChange(ctx context.Context) dnsdriver.ChangeInfo
	GetChange(ctx context.Context, id string) dnsdriver.ChangeInfo
}

// chaosRoute53DNS is chaosDNS over the Route 53 driver, whose change records
// delegate through.
type chaosRoute53DNS struct {
	*chaosDNS
	changeTracker
}

// chaosGCPDNS is chaosDNS over a driver with the GCP extras, which delegate
// through except for record changes.
type chaosGCPDNS struct {
	*chaosDNS
	dnsdriver.GCPExtras
}

// ApplyChange injects the record faults once, before the change applies, so an
// injected fault never leaves half a change behind.
func (c *chaosGCPDNS) ApplyChange(
	ctx context.Context, zoneID string, deletions []dnsdriver.RecordInfo, additions []dnsdriver.RecordConfig,
) error {
	if len(deletions) > 0 {
		if err := applyChaos(ctx, c.engine, "dns", "DeleteRecord"); err != nil {
			return err
		}
	}

	if len(additions) > 0 {
		if err := applyChaos(ctx, c.engine, "dns", "CreateRecord"); err != nil {
			return err
		}
	}

	return c.GCPExtras.ApplyChange(ctx, zoneID, deletions, additions)
}

// ApplyRecordChanges injects the record faults once, before the batch
// applies, so an injected fault never leaves half a batch behind. A wrapped
// driver that does not apply batches answers Unimplemented.
func (c *chaosDNS) ApplyRecordChanges(ctx context.Context, zoneID string, changes []dnsdriver.RecordChange) error {
	b, ok := c.DNS.(dnsdriver.RecordChangeBatcher)
	if !ok {
		return cerrors.New(cerrors.Unimplemented, "the wrapped DNS driver does not apply record change batches")
	}

	if slices.ContainsFunc(changes, func(ch dnsdriver.RecordChange) bool { return ch.Action == dnsdriver.RecordDelete }) {
		if err := applyChaos(ctx, c.engine, "dns", "DeleteRecord"); err != nil {
			return err
		}
	}

	if slices.ContainsFunc(changes, func(ch dnsdriver.RecordChange) bool { return ch.Action != dnsdriver.RecordDelete }) {
		if err := applyChaos(ctx, c.engine, "dns", "CreateRecord"); err != nil {
			return err
		}
	}

	if c.updatesRecord(ctx, zoneID, changes) {
		if err := applyChaos(ctx, c.engine, "dns", "UpdateRecord"); err != nil {
			return err
		}
	}

	return b.ApplyRecordChanges(ctx, zoneID, changes)
}

// updatesRecord reports whether an UPSERT of the batch changes a record set
// that exists when its turn comes, in the zone or by an earlier change. A zone
// that cannot be listed has none; the batch itself reports why.
func (c *chaosDNS) updatesRecord(ctx context.Context, zoneID string, changes []dnsdriver.RecordChange) bool {
	if !slices.ContainsFunc(changes, func(ch dnsdriver.RecordChange) bool { return ch.Action == dnsdriver.RecordUpsert }) {
		return false
	}

	records, err := c.DNS.ListRecords(ctx, zoneID)
	if err != nil {
		return false
	}

	type recordSet struct{ name, rtype, setID string }

	key := func(name, rtype, setID string) recordSet {
		return recordSet{strings.ToLower(name), strings.ToUpper(rtype), setID}
	}

	exists := make(map[recordSet]bool, len(records))
	for i := range records {
		exists[key(records[i].Name, records[i].Type, records[i].SetID)] = true
	}

	for i := range changes {
		k := key(changes[i].Record.Name, changes[i].Record.Type, changes[i].Record.SetID)
		if changes[i].Action == dnsdriver.RecordUpsert && exists[k] {
			return true
		}

		exists[k] = changes[i].Action != dnsdriver.RecordDelete
	}

	return false
}

func (c *chaosDNS) CreateZone(ctx context.Context, cfg dnsdriver.ZoneConfig) (*dnsdriver.ZoneInfo, error) {
	if err := applyChaos(ctx, c.engine, "dns", "CreateZone"); err != nil {
		return nil, err
	}

	return c.DNS.CreateZone(ctx, cfg)
}

func (c *chaosDNS) DeleteZone(ctx context.Context, id string) error {
	if err := applyChaos(ctx, c.engine, "dns", "DeleteZone"); err != nil {
		return err
	}

	return c.DNS.DeleteZone(ctx, id)
}

func (c *chaosDNS) GetZone(ctx context.Context, id string) (*dnsdriver.ZoneInfo, error) {
	if err := applyChaos(ctx, c.engine, "dns", "GetZone"); err != nil {
		return nil, err
	}

	return c.DNS.GetZone(ctx, id)
}

func (c *chaosDNS) ListZones(ctx context.Context, filter scope.Scope) ([]dnsdriver.ZoneInfo, error) {
	if err := applyChaos(ctx, c.engine, "dns", "ListZones"); err != nil {
		return nil, err
	}

	return c.DNS.ListZones(ctx, filter)
}

//nolint:gocritic // cfg is a value type by interface contract
func (c *chaosDNS) CreateRecord(ctx context.Context, cfg dnsdriver.RecordConfig) (*dnsdriver.RecordInfo, error) {
	if err := applyChaos(ctx, c.engine, "dns", "CreateRecord"); err != nil {
		return nil, err
	}

	return c.DNS.CreateRecord(ctx, cfg)
}

func (c *chaosDNS) DeleteRecord(ctx context.Context, zoneID, name, recordType string) error {
	if err := applyChaos(ctx, c.engine, "dns", "DeleteRecord"); err != nil {
		return err
	}

	return c.DNS.DeleteRecord(ctx, zoneID, name, recordType)
}

func (c *chaosDNS) GetRecord(ctx context.Context, zoneID, name, recordType string) (*dnsdriver.RecordInfo, error) {
	if err := applyChaos(ctx, c.engine, "dns", "GetRecord"); err != nil {
		return nil, err
	}

	return c.DNS.GetRecord(ctx, zoneID, name, recordType)
}

func (c *chaosDNS) ListRecords(ctx context.Context, zoneID string) ([]dnsdriver.RecordInfo, error) {
	if err := applyChaos(ctx, c.engine, "dns", "ListRecords"); err != nil {
		return nil, err
	}

	return c.DNS.ListRecords(ctx, zoneID)
}

//nolint:gocritic // cfg is a value type by interface contract
func (c *chaosDNS) UpdateRecord(ctx context.Context, cfg dnsdriver.RecordConfig) (*dnsdriver.RecordInfo, error) {
	if err := applyChaos(ctx, c.engine, "dns", "UpdateRecord"); err != nil {
		return nil, err
	}

	return c.DNS.UpdateRecord(ctx, cfg)
}
