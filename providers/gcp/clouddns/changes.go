package clouddns

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

// AppendChange appends a change to the zone's log. Its id is its index in the
// log, starting at "0", and its StartTime is now unless change has one.
func (m *Mock) AppendChange(_ context.Context, zoneID string, change *driver.GCPChange) (*driver.GCPChange, error) {
	m.extMu.Lock()
	defer m.extMu.Unlock()

	if !m.zones.Has(zoneID) {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	log, _ := m.changes.Get(zoneID)

	rec := *change
	rec.ID = strconv.Itoa(len(log))
	rec.StartTime = cmp.Or(change.StartTime, m.opts.Clock.Now().UTC().Format(time.RFC3339))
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
	_ context.Context, zoneID string, deletions []driver.RecordInfo, additions []driver.RecordConfig,
) error {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	if err := m.checkChange(zoneID, deletions, additions); err != nil {
		return err
	}

	return m.applyChange(zoneID, deletions, additions)
}

// applyChange writes a checked change. The caller holds recMu.
func (m *Mock) applyChange(zoneID string, deletions []driver.RecordInfo, additions []driver.RecordConfig) error {
	for i := range deletions {
		if err := m.deleteRecord(zoneID, deletions[i].Name, deletions[i].Type); err != nil {
			return err
		}
	}

	for i := range additions {
		if _, err := m.createRecord(&additions[i]); err != nil {
			return err
		}
	}

	return nil
}

// checkChange checks the zone exists, every deletion names a record set the
// change deletes once, and every addition is valid and new. The caller holds
// recMu.
func (m *Mock) checkChange(zoneID string, deletions []driver.RecordInfo, additions []driver.RecordConfig) error {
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
		if _, err := m.getRecord(zoneID, deletions[i].Name, deletions[i].Type); err != nil || deleted[key] {
			return cerrors.Newf(cerrors.NotFound, "resource record set %q of type %q not found",
				deletions[i].Name, deletions[i].Type)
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
			return cerrors.Newf(cerrors.AlreadyExists, "resource record set %q of type %q already exists", a.Name, a.Type)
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

// Compile-time check that Mock applies record changes.
var _ driver.RecordChangeBatcher = (*Mock)(nil)

// ApplyRecordChanges applies a Cloud DNS change: its deletions, then its
// additions. Each deletion names a record set exactly as it stands (TTL,
// rrdatas and routing policy), no addition collides with a record set the
// change keeps, and no name is left with a CNAME beside another type. The
// checks and the writes happen under the record lock, so the whole change
// applies or none of it, and concurrent changes apply in one serial order.
func (m *Mock) ApplyRecordChanges(_ context.Context, zoneID string, changes []driver.RecordChange) error {
	deletions, additions, err := splitChange(zoneID, changes)
	if err != nil {
		return err
	}

	m.recMu.Lock()
	defer m.recMu.Unlock()

	if err := m.checkChangeShape(zoneID, deletions, additions); err != nil {
		return err
	}

	if err := m.checkDeletionsMatch(zoneID, deletions); err != nil {
		return err
	}

	if err := m.checkChange(zoneID, deletions, additions); err != nil {
		return err
	}

	if err := m.checkCNAME(zoneID, deletions, additions); err != nil {
		return err
	}

	return m.applyChange(zoneID, deletions, additions)
}

// splitChange turns the changes into a Cloud DNS change: deletions first,
// then additions, and no other action.
func splitChange(zoneID string, changes []driver.RecordChange) ([]driver.RecordInfo, []driver.RecordConfig, error) {
	var (
		deletions []driver.RecordInfo
		additions []driver.RecordConfig
	)

	for i := range changes {
		cfg := changes[i].Record
		cfg.ZoneID = zoneID

		switch action := changes[i].Action; {
		case action == driver.RecordCreate:
			additions = append(additions, cfg)
		case action != driver.RecordDelete:
			return nil, nil, cerrors.Newf(cerrors.InvalidArgument, "a change only deletes and adds record sets, not %q", action)
		case len(additions) > 0:
			return nil, nil, cerrors.New(cerrors.InvalidArgument, "a change lists its deletions before its additions")
		default:
			deletions = append(deletions, driver.RecordInfo{
				ZoneID: zoneID, Name: cfg.Name, Type: cfg.Type, TTL: cfg.TTL, Values: cfg.Values, RoutingPolicy: cfg.RoutingPolicy,
			})
		}
	}

	return deletions, additions, nil
}

// checkDeletionsMatch checks every deletion names an existing record set with
// its current TTL, routing policy and rrdatas (in any order).
func (m *Mock) checkDeletionsMatch(zoneID string, deletions []driver.RecordInfo) error {
	for i := range deletions {
		d := &deletions[i]

		rec, err := m.getRecord(zoneID, d.Name, d.Type)
		if err != nil {
			return err
		}

		if !sameRecordSet(rec, d) {
			return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.ReasonDeletionMismatch,
				"the deletion for %s (%s) does not match the existing record set", d.Name, d.Type)
		}
	}

	return nil
}

func sameRecordSet(a, b *driver.RecordInfo) bool {
	if a.TTL != b.TTL || !sameRouting(a.RoutingPolicy, b.RoutingPolicy) {
		return false
	}

	x, y := slices.Clone(a.Values), slices.Clone(b.Values)
	slices.Sort(x)
	slices.Sort(y)

	return slices.Equal(x, y)
}

// sameRouting compares two routing policies by their wire form, so a nil and
// an empty list are equal.
func sameRouting(a, b *driver.RoutingPolicy) bool {
	x, xerr := json.Marshal(a)
	y, yerr := json.Marshal(b)

	return xerr == nil && yerr == nil && bytes.Equal(x, y)
}

// checkCNAME rejects a change that would leave a name with a CNAME record set
// beside a record set of another type.
func (m *Mock) checkCNAME(zoneID string, deletions []driver.RecordInfo, additions []driver.RecordConfig) error {
	deleting := make(map[string]bool, len(deletions))
	for i := range deletions {
		deleting[deletions[i].Name+"|"+deletions[i].Type] = true
	}

	types := map[string]map[string]bool{}
	add := func(name, rtype string) {
		if types[name] == nil {
			types[name] = map[string]bool{}
		}

		types[name][rtype] = true
	}

	all := m.records.SortedValues()
	for i := range all {
		if all[i].ZoneID == zoneID && !deleting[all[i].Name+"|"+all[i].Type] {
			add(all[i].Name, all[i].Type)
		}
	}

	for i := range additions {
		add(additions[i].Name, additions[i].Type)
	}

	for i := range additions {
		if t := types[additions[i].Name]; t[typeCNAME] && len(t) > 1 {
			return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.ReasonCNAMEConflict,
				"the resource record set at %s would have a CNAME alongside another type", additions[i].Name)
		}
	}

	return nil
}

// GetZoneChange returns one of the applied changes of a zone.
func (m *Mock) GetZoneChange(ctx context.Context, zoneID, id string) (*driver.GCPChange, error) {
	all, err := m.ListChanges(ctx, zoneID)
	if err != nil {
		return nil, err
	}

	for i := range all {
		if all[i].ID == id {
			return &all[i], nil
		}
	}

	return nil, cerrors.New(cerrors.NotFound, "change "+id+" not found")
}
