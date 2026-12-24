package clouddns

import (
	"context"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

// AppendChange appends a change to the zone's log. Its id is its index in the
// log, starting at "0".
func (m *Mock) AppendChange(_ context.Context, zoneID string, change *driver.GCPChange) (*driver.GCPChange, error) {
	m.extMu.Lock()
	defer m.extMu.Unlock()

	if !m.zones.Has(zoneID) {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	log, _ := m.changes.Get(zoneID)

	rec := *change
	rec.ID = strconv.Itoa(len(log))
	rec.Additions = cloneRecords(change.Additions)
	rec.Deletions = cloneRecords(change.Deletions)

	// Copy before appending so a slice handed out by ListChanges is never written.
	m.changes.Set(zoneID, append(log[:len(log):len(log)], rec))

	return &rec, nil
}

// ListChanges returns the zone's changes, oldest first.
func (m *Mock) ListChanges(_ context.Context, zoneID string) ([]driver.GCPChange, error) {
	if !m.zones.Has(zoneID) {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	log, _ := m.changes.Get(zoneID)
	out := make([]driver.GCPChange, len(log))

	for i := range log {
		out[i] = log[i]
		out[i].Additions = cloneRecords(log[i].Additions)
		out[i].Deletions = cloneRecords(log[i].Deletions)
	}

	return out, nil
}

func cloneRecords(in []driver.RecordInfo) []driver.RecordInfo {
	if len(in) == 0 {
		return nil
	}

	out := make([]driver.RecordInfo, len(in))

	for i := range in {
		out[i] = in[i]
		out[i].Values = append([]string(nil), in[i].Values...)
		out[i].RoutingPolicy = cloneRouting(in[i].RoutingPolicy)
	}

	return out
}

// ApplyChange deletes and then adds record sets. Every step that can fail is
// checked first, so a rejected change mutates nothing.
func (m *Mock) ApplyChange(
	ctx context.Context, zoneID string, deletions []driver.RecordInfo, additions []driver.RecordConfig,
) error {
	m.extMu.Lock()
	defer m.extMu.Unlock()

	if err := m.checkChange(ctx, zoneID, deletions, additions); err != nil {
		return err
	}

	for i := range deletions {
		if err := m.DeleteRecord(ctx, zoneID, deletions[i].Name, deletions[i].Type); err != nil {
			return err
		}
	}

	for i := range additions {
		if _, err := m.CreateRecord(ctx, additions[i]); err != nil {
			return err
		}
	}

	return nil
}

func (m *Mock) checkChange(
	ctx context.Context, zoneID string, deletions []driver.RecordInfo, additions []driver.RecordConfig,
) error {
	if !m.zones.Has(zoneID) {
		return cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	deleted := make(map[string]bool, len(deletions))

	for i := range deletions {
		d := &deletions[i]
		if err := checkIdentity(d.Name, d.Type, d.TTL); err != nil {
			return err
		}

		key := recordKey(zoneID, deletions[i].Name, deletions[i].Type, "")
		if _, err := m.GetRecord(ctx, zoneID, deletions[i].Name, deletions[i].Type); err != nil || deleted[key] {
			return cerrors.Newf(cerrors.NotFound, "resource record set %q of type %q not found in zone %q",
				deletions[i].Name, deletions[i].Type, zoneID)
		}

		deleted[key] = true
	}

	return m.checkAdditions(zoneID, deleted, additions)
}

// checkAdditions validates each addition and rejects one that collides with a
// record the change does not delete.
func (m *Mock) checkAdditions(zoneID string, deleted map[string]bool, additions []driver.RecordConfig) error {
	added := make(map[string]bool, len(additions))

	for i := range additions {
		a := &additions[i]
		if err := m.checkAddition(a); err != nil {
			return err
		}

		key := recordKey(zoneID, a.Name, a.Type, a.SetID)
		if added[key] || (m.records.Has(key) && !deleted[key]) {
			return cerrors.Newf(cerrors.AlreadyExists, "resource record set %q already exists in zone %q", a.Name, zoneID)
		}

		added[key] = true
	}

	return nil
}

// checkAddition is every check CreateRecord or the wire applies to one record,
// run before a change mutates anything.
func (m *Mock) checkAddition(a *driver.RecordConfig) error {
	if err := checkIdentity(a.Name, a.Type, a.TTL); err != nil {
		return err
	}

	if len(a.Values) == 0 && a.RoutingPolicy == nil {
		return cerrors.Newf(cerrors.InvalidArgument, "record %q needs rrdatas or a routingPolicy", a.Name)
	}

	return m.ValidateRecordSet(a)
}

func checkIdentity(name, rtype string, ttl int) error {
	switch {
	case name == "":
		return cerrors.New(cerrors.InvalidArgument, "record name is required")
	case rtype == "":
		return cerrors.New(cerrors.InvalidArgument, "record type is required")
	case ttl < 0:
		return cerrors.Newf(cerrors.InvalidArgument, "record %q has a negative ttl", name)
	default:
		return nil
	}
}
