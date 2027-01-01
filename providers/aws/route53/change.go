package route53

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

const (
	typeCNAME = "CNAME"
	typeNS    = "NS"
	typeSOA   = "SOA"
)

// Compile-time check that Mock applies change batches.
var _ driver.RecordChangeBatcher = (*Mock)(nil)

// ApplyRecordChanges applies a Route 53 change batch. The changes run in
// order, each checked against the zone as the earlier ones leave it; a DELETE
// repeats the record set's current TTL and values; the apex SOA and NS record
// sets survive the batch, and a CNAME it leaves shares its name with no other
// type. Either every change applies or none does: the check
// and the writes happen under the record lock, so batches sent through any
// region's endpoint apply in one serial order.
func (m *Mock) ApplyRecordChanges(_ context.Context, zoneID string, changes []driver.RecordChange) error {
	m.recMu.Lock()
	defer m.recMu.Unlock()

	zone, ok := m.zones.Get(zoneID)
	if !ok {
		return errors.Newf(errors.NotFound, "zone %q not found", zoneID)
	}

	if err := validateChanges(zone.Name, changes); err != nil {
		return err
	}

	b := m.newBatch(zoneID)

	for i := range changes {
		if err := b.fold(changes[i].Action, &changes[i].Record); err != nil {
			return err
		}
	}

	if err := b.checkApex(zone.Name); err != nil {
		return err
	}

	if err := b.checkCNAME(zone.Name, changes); err != nil {
		return err
	}

	m.applyBatch(zoneID, changes, b.stored)

	return nil
}

// batch is the view of a zone's record sets a change batch is checked
// against. Record sets are matched case-insensitively by name, type and set
// id (foldKey). present tracks the batch's effect so far: true for a record
// set that exists, false for one the batch deleted, absent for one it never
// touched. before holds the record sets as they were before the batch; stored
// maps each record set that exists before the batch to its store key.
type batch struct {
	zoneID  string
	present map[string]bool
	before  map[string]*driver.RecordInfo
	stored  map[string]string
}

func (m *Mock) newBatch(zoneID string) *batch {
	b := &batch{zoneID: zoneID, present: map[string]bool{}, before: map[string]*driver.RecordInfo{}, stored: map[string]string{}}

	records := m.records.Filter(func(_ string, r driver.RecordInfo) bool { return r.ZoneID == zoneID })

	for key := range records {
		rec := records[key]
		fk := foldKey(rec.Name, rec.Type, rec.SetID)
		b.present[fk] = true
		b.before[fk] = &rec
		b.stored[fk] = key
	}

	return b
}

// foldKey identifies a record set the way Route 53 compares them: the name
// and type are case-insensitive and the set id tells routing siblings apart.
func foldKey(name, rtype, setID string) string {
	return strings.ToLower(name) + "|" + strings.ToUpper(rtype) + "|" + setID
}

// fold checks a change's action against the record set's presence and
// records its effect.
func (b *batch) fold(action driver.RecordChangeAction, rr *driver.RecordConfig) error {
	key := foldKey(rr.Name, rr.Type, rr.SetID)

	switch action {
	case driver.RecordCreate:
		if b.present[key] {
			return errors.Newf(errors.AlreadyExists, "record set %q %s already exists", rr.Name, rr.Type)
		}

		b.present[key] = true
	case driver.RecordDelete:
		if !b.present[key] {
			return errors.Newf(errors.NotFound, "record set %q %s not found", rr.Name, rr.Type)
		}

		// A DELETE repeats the exact TTL and values of a record set that was
		// there before the batch; one the batch created has none to match.
		if cur, ok := b.before[key]; ok && !deleteMatchesRecord(cur, rr) {
			return errors.Newf(errors.FailedPrecondition,
				"Tried to delete resource record set [name=%s, type=%s] but the values provided do not match the current values",
				fqdn(rr.Name), rr.Type)
		}

		b.present[key] = false
	case driver.RecordUpsert:
		b.present[key] = true
	default:
		return errors.Newf(errors.InvalidArgument, "unsupported change action %q", action)
	}

	return nil
}

// checkApex rejects a batch whose net effect deletes the zone's apex SOA or NS
// record set. A DELETE and CREATE (or an UPSERT) of either in one batch nets to
// present and is allowed. An apex record set the batch never touched is left
// alone.
func (b *batch) checkApex(zoneName string) error {
	if seeded, touched := b.present[foldKey(zoneName, typeSOA, "")]; touched && !seeded {
		return errors.New(errors.FailedPrecondition, "A HostedZone must contain exactly one SOA record")
	}

	if seeded, touched := b.present[foldKey(zoneName, typeNS, "")]; touched && !seeded {
		return errors.New(errors.FailedPrecondition, "A HostedZone must contain at least one NS record for the zone itself")
	}

	return nil
}

// checkCNAME rejects a batch that leaves one of its record sets beside another
// type at the same name when either of the two is a CNAME. A record set the
// batch deletes again is not checked. The messages are Route 53's own.
func (b *batch) checkCNAME(zoneName string, changes []driver.RecordChange) error {
	types := b.typesByName()

	for i := range changes {
		rr := &changes[i].Record
		at := types[nameKey(rr.Name)]

		if !b.present[foldKey(rr.Name, rr.Type, rr.SetID)] || !at[typeCNAME] || len(at) == 1 {
			continue
		}

		if strings.EqualFold(rr.Type, typeCNAME) {
			return errors.Newf(errors.FailedPrecondition,
				"RRSet of type CNAME with DNS name %s is not permitted as it conflicts with other records with the same DNS name in zone %s",
				fqdn(rr.Name), fqdn(zoneName))
		}

		return errors.Newf(errors.FailedPrecondition,
			"RRSet of type %s with DNS name %s is not permitted because a conflicting RRSet of type CNAME "+
				"with the same DNS name already exists in zone %s", rr.Type, fqdn(rr.Name), fqdn(zoneName))
	}

	return nil
}

// typesByName lists the record types present at each name (nameKey).
func (b *batch) typesByName() map[string]map[string]bool {
	out := map[string]map[string]bool{}

	for key, present := range b.present {
		if !present {
			continue
		}

		name, rest, _ := strings.Cut(key, "|")
		rtype, _, _ := strings.Cut(rest, "|")
		name = nameKey(name)

		if out[name] == nil {
			out[name] = map[string]bool{}
		}

		out[name][rtype] = true
	}

	return out
}

// nameKey is a DNS name in the form two equal names share.
func nameKey(name string) string {
	return strings.ToLower(strings.TrimSuffix(name, "."))
}

// applyBatch writes a checked batch. stored maps each record set that exists
// to its store key and is updated as the changes apply. The caller holds
// recMu.
func (m *Mock) applyBatch(zoneID string, changes []driver.RecordChange, stored map[string]string) {
	delta := 0

	for i := range changes {
		cfg := changes[i].Record
		cfg.ZoneID = zoneID
		fk := foldKey(cfg.Name, cfg.Type, cfg.SetID)
		old, exists := stored[fk]

		switch changes[i].Action {
		case driver.RecordDelete:
			m.records.Delete(old)
			delete(stored, fk)

			delta--
		case driver.RecordCreate, driver.RecordUpsert:
			key := recordKey(zoneID, cfg.Name, cfg.Type, cfg.SetID)
			if exists && old != key {
				m.records.Delete(old)
			}

			m.records.Set(key, recordFromConfig(cfg))
			stored[fk] = key

			if !exists {
				delta++
			}
		}
	}

	m.zones.Update(zoneID, func(z driver.ZoneInfo) driver.ZoneInfo {
		z.RecordCount += delta
		return z
	})
}

// deleteMatchesRecord reports whether a DELETE repeats the stored record set:
// the same alias target for an alias record, else the same TTL and the same
// values in any order.
func deleteMatchesRecord(cur *driver.RecordInfo, rr *driver.RecordConfig) bool {
	if cur.AliasTarget != nil || rr.AliasTarget != nil {
		if cur.AliasTarget == nil || rr.AliasTarget == nil {
			return false
		}

		return sameDNSName(cur.AliasTarget.DNSName, rr.AliasTarget.DNSName) &&
			cur.AliasTarget.HostedZoneID == rr.AliasTarget.HostedZoneID
	}

	if cur.TTL != rr.TTL || len(cur.Values) != len(rr.Values) {
		return false
	}

	got := slices.Clone(cur.Values)
	want := slices.Clone(rr.Values)

	slices.Sort(got)
	slices.Sort(want)

	return slices.Equal(got, want)
}

// sameDNSName reports whether two DNS names are equal, ignoring case and a
// trailing dot.
func sameDNSName(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

// zoneMatchName writes a name so that two spellings of it compare equal: the
// \ooo escapes become the bytes they stand for, ASCII letters become lower case
// and the trailing dot goes. An escaped dot stays escaped, because it is part of
// a label and not the end of one. Every backslash is written as an escape, so a
// literal one equals \134.
func zoneMatchName(name string) string {
	name = strings.TrimSuffix(name, ".")
	out := make([]byte, 0, len(name))

	for i := 0; i < len(name); i++ {
		ch, escaped := name[i], false

		if ch == '\\' && i+3 < len(name) {
			if v, err := strconv.ParseUint(name[i+1:i+4], 8, 8); err == nil {
				ch, escaped = byte(v), true
				i += 3
			}
		}

		switch {
		case ch == '\\':
			out = append(out, `\134`...)
		case ch == '.' && escaped:
			out = append(out, `\056`...)
		case ch >= 'A' && ch <= 'Z':
			out = append(out, ch-'A'+'a')
		default:
			out = append(out, ch)
		}
	}

	return string(out)
}

// inZone reports whether a record name is the zone's own name or below it.
func inZone(name, zoneName string) bool {
	name, zoneName = zoneMatchName(name), zoneMatchName(zoneName)

	return name == zoneName || strings.HasSuffix(name, "."+zoneName)
}

func fqdn(name string) string {
	if name == "" || strings.HasSuffix(name, ".") {
		return name
	}

	return name + "."
}

// changeStatusInsync is the status of every change: changes apply synchronously.
const changeStatusInsync = "INSYNC"

// NewChange returns the change record of a mutating call: a fresh id, INSYNC,
// and the submit time on the provider clock.
func (m *Mock) NewChange(context.Context) driver.ChangeInfo {
	return driver.ChangeInfo{ID: idgen.Route53ChangeID(), Status: changeStatusInsync, SubmittedAt: m.opts.Clock.Now().UTC()}
}

// GetChange reports any change id INSYNC as of now on the provider clock.
// Changes apply synchronously and are not stored.
func (m *Mock) GetChange(_ context.Context, id string) driver.ChangeInfo {
	return driver.ChangeInfo{ID: id, Status: changeStatusInsync, SubmittedAt: m.opts.Clock.Now().UTC()}
}

// recordTypes is the RRType enum real Route 53 accepts.
//
//nolint:gochecknoglobals // read-only lookup table.
var recordTypes = map[string]bool{
	typeSOA: true, "A": true, "TXT": true, typeNS: true, typeCNAME: true, "MX": true,
	"NAPTR": true, "PTR": true, "SRV": true, "SPF": true, "AAAA": true, "CAA": true,
	"DS": true, "TLSA": true, "SSHFP": true, "SVCB": true, "HTTPS": true,
}

// exactlyOneOfMsg is the InvalidInput text real Route 53 returns when a record
// set has both or neither of an alias and a TTL with values.
const exactlyOneOfMsg = "Invalid request: Expected exactly one of [AliasTarget, all of [TTL, and ResourceRecords], " +
	"or TrafficPolicyInstanceId], but found %s in Change with [Name=%s, Type=%s]"

// validateChanges checks every change on its own, before the batch is compared
// with the zone's record sets.
func validateChanges(zoneName string, changes []driver.RecordChange) error {
	for i := range changes {
		if err := validateChange(zoneName, &changes[i]); err != nil {
			return err
		}
	}

	return nil
}

// validateRecordPlace checks a record set against the zone's name and its
// routing policy.
func validateRecordPlace(zoneName string, ch *driver.RecordChange) error {
	rr := &ch.Record

	// A DELETE of such a name is refused later: it matches no stored record set.
	if ch.Action != driver.RecordDelete && !inZone(rr.Name, zoneName) {
		return errors.Newf(errors.FailedPrecondition,
			"RRSet with DNS name %s is not permitted in zone %s", fqdn(rr.Name), fqdn(zoneName))
	}

	// The apex holds the SOA and NS record sets, so it can only use an address or
	// an alias.
	if strings.EqualFold(rr.Type, typeCNAME) && sameDNSName(rr.Name, zoneName) {
		return errors.Newf(errors.FailedPrecondition,
			"RRSet of type CNAME with DNS name %s is not permitted at apex in zone %s", fqdn(rr.Name), fqdn(zoneName))
	}

	// The set identifier tells weighted record sets of one name and type apart.
	if rr.Weight != nil && rr.SetID == "" {
		return errors.Newf(errors.FailedPrecondition,
			"record set %q %s: SetIdentifier is required for weighted routing", rr.Name, rr.Type)
	}

	return nil
}

func validateChange(zoneName string, ch *driver.RecordChange) error {
	rr := &ch.Record

	if rr.Name == "" || rr.Type == "" {
		return errors.New(errors.InvalidArgument, "record set name and type are required")
	}

	if err := validateRecordType(rr.Type); err != nil {
		return err
	}

	if err := validateRecordShape(ch); err != nil {
		return err
	}

	if err := validateRecordPlace(zoneName, ch); err != nil {
		return err
	}

	if err := validateRecordValues(rr); err != nil {
		return err
	}

	switch ch.Action {
	case driver.RecordCreate, driver.RecordDelete, driver.RecordUpsert:
		return nil
	default:
		return errors.Newf(errors.InvalidArgument, "unsupported change action %q", ch.Action)
	}
}

// validateRecordType rejects a type outside the RRType enum. Case is ignored,
// the same way record sets are matched.
func validateRecordType(rtype string) error {
	if recordTypes[strings.ToUpper(rtype)] {
		return nil
	}

	return errors.Newf(errors.InvalidArgument,
		"1 validation error detected: Value '%s' at 'resourceRecordSet.type' failed to satisfy constraint: "+
			"Member must satisfy enum value set: [SOA, A, TXT, NS, CNAME, MX, NAPTR, PTR, SRV, SPF, AAAA, CAA, DS, "+
			"TLSA, SSHFP, SVCB, HTTPS]", rtype)
}

// validateRecordShape checks that a record set is either an alias or a plain
// record with a TTL and at least one value.
func validateRecordShape(ch *driver.RecordChange) error {
	rr := &ch.Record
	hasTTL := ch.TTLSet || rr.TTL != 0

	if rr.AliasTarget != nil && (hasTTL || len(rr.Values) > 0) {
		return errors.Newf(errors.InvalidArgument, exactlyOneOfMsg, "more than one", rr.Name, rr.Type)
	}

	if rr.AliasTarget == nil && (!hasTTL || len(rr.Values) == 0) {
		return errors.Newf(errors.InvalidArgument, exactlyOneOfMsg, "none", rr.Name, rr.Type)
	}

	return nil
}

// validateRecordValues checks the values of a plain record against its type.
func validateRecordValues(rr *driver.RecordConfig) error {
	if rr.AliasTarget != nil {
		return nil
	}

	if strings.EqualFold(rr.Type, typeCNAME) && len(rr.Values) != 1 {
		return errors.Newf(errors.FailedPrecondition,
			"RRSet of type CNAME with DNS name %s must have exactly one value", fqdn(rr.Name))
	}

	return validateAddresses(rr)
}

// validateAddresses words a bad A or AAAA value the way Route 53 does.
func validateAddresses(rr *driver.RecordConfig) error {
	bad, ok := errors.DetailOf[driver.InvalidRecordValue](driver.ValidateAddresses(rr.Type, rr.Values))
	if !ok {
		return nil
	}

	if strings.EqualFold(rr.Type, "A") {
		return errors.Newf(errors.FailedPrecondition,
			"[Invalid Resource Record: 'FATAL problem: ARRDATAIllegalIPv4Address "+
				"(Value is not a valid IPv4 address) encountered with '%s'']", bad.Value)
	}

	return errors.Newf(errors.FailedPrecondition,
		"[Invalid Resource Record: 'FATAL problem: AAAARRDATAIllegalIPv6Address "+
			"(Value is not a valid IPv6 address) encountered with '%s'']", bad.Value)
}
