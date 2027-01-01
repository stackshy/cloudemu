package route53

import (
	"context"
	"fmt"
	"regexp"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

func aRecord(name, value string) driver.RecordConfig {
	return driver.RecordConfig{Name: name, Type: "A", TTL: 60, Values: []string{value}}
}

func change(action driver.RecordChangeAction, cfg driver.RecordConfig) driver.RecordChange {
	return driver.RecordChange{Action: action, Record: cfg}
}

// zoneWithApex is a zone holding its apex SOA and NS record sets and one A
// record set, like a hosted zone made over the wire.
func zoneWithApex(t *testing.T, m *Mock) string {
	t.Helper()

	z := createTestZone(m)
	ns := driver.RecordConfig{Name: "example.com", Type: "NS", TTL: 172800, Values: []string{"ns-1.example.net."}}
	soa := driver.RecordConfig{Name: "example.com", Type: "SOA", TTL: 900, Values: []string{"ns-1.example.net. admin. 1 7200 900 1209600 86400"}}

	err := m.ApplyRecordChanges(context.Background(), z.ID, []driver.RecordChange{
		change(driver.RecordCreate, ns), change(driver.RecordCreate, soa), change(driver.RecordCreate, aRecord("www.example.com", "192.0.2.1")),
	})
	requireNoError(t, err)

	return z.ID
}

func TestApplyRecordChangesAllOrNothing(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name    string
		changes []driver.RecordChange
		code    func(error) bool
	}{
		{"delete of a missing record set", []driver.RecordChange{
			change(driver.RecordCreate, aRecord("new.example.com", "192.0.2.2")),
			change(driver.RecordDelete, aRecord("gone.example.com", "192.0.2.3")),
		}, errors.IsNotFound},
		{"create of an existing record set, any case", []driver.RecordChange{
			change(driver.RecordCreate, aRecord("new.example.com", "192.0.2.2")),
			change(driver.RecordCreate, aRecord("WWW.example.com", "192.0.2.9")),
		}, errors.IsAlreadyExists},
		{"delete with other values", []driver.RecordChange{
			change(driver.RecordCreate, aRecord("new.example.com", "192.0.2.2")),
			change(driver.RecordDelete, aRecord("www.example.com", "192.0.2.9")),
		}, errors.IsFailedPrecondition},
		{"apex SOA deleted outright", []driver.RecordChange{
			change(driver.RecordCreate, aRecord("new.example.com", "192.0.2.2")),
			change(driver.RecordDelete, driver.RecordConfig{Name: "example.com", Type: "SOA", TTL: 900,
				Values: []string{"ns-1.example.net. admin. 1 7200 900 1209600 86400"}}),
		}, errors.IsFailedPrecondition},
		{"bad address", []driver.RecordChange{
			change(driver.RecordCreate, aRecord("new.example.com", "192.0.2.2")),
			change(driver.RecordUpsert, aRecord("www.example.com", "not-an-ip")),
		}, errors.IsFailedPrecondition},
		{"unknown action", []driver.RecordChange{
			change(driver.RecordCreate, aRecord("new.example.com", "192.0.2.2")),
			change("MOVE", aRecord("www.example.com", "192.0.2.1")),
		}, errors.IsInvalidArgument},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			zoneID := zoneWithApex(t, m)

			if err := m.ApplyRecordChanges(ctx, zoneID, tc.changes); !tc.code(err) {
				t.Fatalf("ApplyRecordChanges = %v", err)
			}

			if _, err := m.GetRecord(ctx, zoneID, "new.example.com", "A"); !errors.IsNotFound(err) {
				t.Fatalf("a refused batch applied its first change: %v", err)
			}

			z, _ := m.GetZone(ctx, zoneID)
			assertEqual(t, 3, z.RecordCount)
		})
	}
}

func TestApplyRecordChangesInOrder(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	zoneID := zoneWithApex(t, m)

	// Delete with the stored values in another case, re-create, upsert a new
	// record set and replace the apex NS: all in one batch.
	err := m.ApplyRecordChanges(ctx, zoneID, []driver.RecordChange{
		change(driver.RecordDelete, aRecord("WWW.example.com", "192.0.2.1")),
		change(driver.RecordCreate, aRecord("www.example.com", "192.0.2.5")),
		change(driver.RecordUpsert, aRecord("api.example.com", "192.0.2.6")),
		change(driver.RecordUpsert, aRecord("api.example.com", "192.0.2.7")),
		change(driver.RecordDelete, driver.RecordConfig{Name: "example.com", Type: "NS", TTL: 172800, Values: []string{"ns-1.example.net."}}),
		change(driver.RecordCreate, driver.RecordConfig{Name: "example.com", Type: "NS", TTL: 300, Values: []string{"ns-2.example.net."}}),
	})
	requireNoError(t, err)

	for name, want := range map[string]string{"www.example.com": "192.0.2.5", "api.example.com": "192.0.2.7"} {
		rec, err := m.GetRecord(ctx, zoneID, name, "A")
		requireNoError(t, err)
		assertEqual(t, want, rec.Values[0])
	}

	z, _ := m.GetZone(ctx, zoneID)
	assertEqual(t, 4, z.RecordCount)
}

// TestApplyRecordChangesConcurrent races batches that each swap the same token
// record: they apply in one serial order, so exactly one wins and no refused
// batch leaves a record. Run with -race.
func TestApplyRecordChangesConcurrent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	zoneID := zoneWithApex(t, m)

	const racers = 32

	token := aRecord("token.example.com", "198.51.100.1")
	requireNoError(t, m.ApplyRecordChanges(ctx, zoneID, []driver.RecordChange{change(driver.RecordCreate, token)}))

	errs := make([]error, racers)
	start := make(chan struct{})

	var wg sync.WaitGroup

	for i := range racers {
		wg.Go(func() {
			<-start

			errs[i] = m.ApplyRecordChanges(ctx, zoneID, []driver.RecordChange{
				change(driver.RecordCreate, aRecord(fmt.Sprintf("racer-%d.example.com", i), "192.0.2.10")),
				change(driver.RecordDelete, token),
				change(driver.RecordCreate, aRecord("token.example.com", fmt.Sprintf("203.0.113.%d", i+1))),
			})
		})
	}

	close(start)
	wg.Wait()

	winner := -1

	for i, err := range errs {
		_, gerr := m.GetRecord(ctx, zoneID, fmt.Sprintf("racer-%d.example.com", i), "A")

		switch {
		case err == nil && winner >= 0:
			t.Fatalf("batches %d and %d both applied", winner, i)
		case err == nil:
			winner = i
		case !errors.IsFailedPrecondition(err):
			t.Fatalf("batch %d refused with %v, want FailedPrecondition", i, err)
		case gerr == nil:
			t.Fatalf("refused batch %d left its record", i)
		}
	}

	rec, err := m.GetRecord(ctx, zoneID, "token.example.com", "A")
	requireNoError(t, err)

	if winner < 0 || rec.Values[0] != fmt.Sprintf("203.0.113.%d", winner+1) {
		t.Fatalf("winner %d, token %v", winner, rec.Values)
	}
}

// TestDeleteZoneConcurrentWithBatch races DeleteZone against a batch adding a
// record: either the batch wins and the zone stays with its record, or the
// zone goes and the batch finds no zone. Run with -race.
func TestDeleteZoneConcurrentWithBatch(t *testing.T) {
	ctx := context.Background()

	for range 50 {
		m := newTestMock()
		z := createTestZone(m)

		var batchErr, deleteErr error

		var wg sync.WaitGroup

		wg.Go(func() {
			batchErr = m.ApplyRecordChanges(ctx, z.ID, []driver.RecordChange{change(driver.RecordCreate, aRecord("www.example.com", "192.0.2.1"))})
		})
		wg.Go(func() { deleteErr = m.DeleteZone(ctx, z.ID) })
		wg.Wait()

		_, zerr := m.GetZone(ctx, z.ID)

		switch {
		case batchErr == nil && (deleteErr == nil || zerr != nil):
			t.Fatalf("batch applied but the zone was deleted: delete %v", deleteErr)
		case batchErr != nil && (!errors.IsNotFound(batchErr) || deleteErr != nil):
			t.Fatalf("batch %v, delete %v", batchErr, deleteErr)
		}
	}
}

var changeIDShape = regexp.MustCompile(`^C[A-Z0-9]{14}$`)

// TestNewChangeSubmittedAtUsesClock: a change record carries a fresh id and
// the provider clock time.
func TestNewChangeSubmittedAtUsesClock(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	a, b := m.NewChange(ctx), m.NewChange(ctx)
	if !changeIDShape.MatchString(a.ID) || a.ID == b.ID {
		t.Fatalf("change ids %q, %q, want two distinct C + 14 uppercase alphanumerics", a.ID, b.ID)
	}

	if a.Status != "INSYNC" || !a.SubmittedAt.Equal(m.opts.Clock.Now()) {
		t.Fatalf("NewChange = %+v, want INSYNC at %v", a, m.opts.Clock.Now())
	}

	if got := m.GetChange(ctx, a.ID); got.ID != a.ID || got.Status != "INSYNC" || !got.SubmittedAt.Equal(m.opts.Clock.Now()) {
		t.Fatalf("GetChange = %+v, want %s INSYNC at %v", got, a.ID, m.opts.Clock.Now())
	}
}

func cnameRecord(name, target string) driver.RecordConfig {
	return driver.RecordConfig{Name: name, Type: "CNAME", TTL: 60, Values: []string{target}}
}

// TestCNAMEStandsAlone: no other record set may share a name with a CNAME. The
// check is on what a batch leaves behind, so a batch may swap an A for a
// CNAME, and a refused batch applies nothing.
func TestCNAMEStandsAlone(t *testing.T) {
	ctx := context.Background()
	www := aRecord("www.example.com", "192.0.2.1")
	alias := change(driver.RecordCreate, cnameRecord("alias.example.com", "www.example.com"))
	blue := cnameRecord("w.example.com", "blue.example.com")
	green := cnameRecord("w.example.com", "green.example.com")
	blue.SetID, green.SetID = "blue", "green"

	tests := []struct {
		name    string
		changes []driver.RecordChange
		refused string
	}{
		{"cname beside an A, any case", []driver.RecordChange{
			change(driver.RecordCreate, cnameRecord("WWW.example.com.", "b.example.com")),
		}, "RRSet of type CNAME with DNS name WWW.example.com. is not permitted as it conflicts with " +
			"other records with the same DNS name in zone example.com."},
		{"A beside a cname", []driver.RecordChange{alias, change(driver.RecordUpsert, aRecord("alias.example.com", "192.0.2.3"))},
			"RRSet of type CNAME with DNS name alias.example.com. is not permitted as it conflicts with " +
				"other records with the same DNS name in zone example.com."},
		{"swap in one batch", []driver.RecordChange{
			change(driver.RecordDelete, www), change(driver.RecordCreate, cnameRecord("www.example.com", "b.example.com")),
		}, ""},
		{"replace a cname", []driver.RecordChange{
			alias, change(driver.RecordUpsert, cnameRecord("alias.example.com", "c.example.com")),
		}, ""},
		{"routing siblings", []driver.RecordChange{change(driver.RecordCreate, blue), change(driver.RecordCreate, green)}, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			zoneID := zoneWithApex(t, m)
			before, _ := m.ListRecords(ctx, zoneID)

			err := m.ApplyRecordChanges(ctx, zoneID, tc.changes)
			if tc.refused == "" {
				requireNoError(t, err)
				return
			}

			if !errors.IsFailedPrecondition(err) || errors.Message(err) != tc.refused {
				t.Fatalf("ApplyRecordChanges = %v, want FailedPrecondition %q", err, tc.refused)
			}

			after, _ := m.ListRecords(ctx, zoneID)
			assertEqual(t, len(before), len(after))
		})
	}
}

// TestCreateRecordBesideCNAME: the single create follows the same rule.
func TestCreateRecordBesideCNAME(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	z := createTestZone(m)

	cname := cnameRecord("a.example.com", "b.example.com")
	cname.ZoneID = z.ID
	_, err := m.CreateRecord(ctx, cname)
	requireNoError(t, err)

	rec := aRecord("a.example.com", "192.0.2.1")
	rec.ZoneID = z.ID

	want := "RRSet of type A with DNS name a.example.com. is not permitted because a conflicting RRSet of type CNAME " +
		"with the same DNS name already exists in zone example.com."
	if _, err = m.CreateRecord(ctx, rec); !errors.IsFailedPrecondition(err) || errors.Message(err) != want {
		t.Fatalf("CreateRecord beside a CNAME = %v, want FailedPrecondition %q", err, want)
	}

	records, _ := m.ListRecords(ctx, z.ID)
	assertEqual(t, 1, len(records))
}

// TestRecordNameInsideZone: CREATE and UPSERT refuse a name outside the zone,
// and nothing of the batch applies.
func TestRecordNameInsideZone(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		zone, name string
		refused    bool
	}{
		{zone: "example.com", name: "example.com"},
		{zone: "example.com", name: "example.com."},
		{zone: "example.com", name: "WWW.Example.COM."},
		{zone: "Example.com.", name: "a.b.example.com"},
		{zone: "example.com", name: "*.example.com"},
		{zone: "example.com", name: `\052.example.com.`},
		{zone: "0/26.2.0.192.in-addr.arpa", name: `1.0\05726.2.0.192.in-addr.arpa`},
		{zone: `0\05726.2.0.192.in-addr.arpa`, name: "1.0/26.2.0.192.in-addr.arpa"},
		{zone: "example.com", name: "www.other.org", refused: true},
		{zone: "example.com", name: "www", refused: true},
		{zone: "example.com", name: "com", refused: true},
		{zone: "example.com", name: "badexample.com", refused: true},
		{zone: "example.com", name: `bad\056example.com`, refused: true},
		{zone: "example.com", name: "example.com.other.org", refused: true},
		{zone: `a\056b.example`, name: `x.a\056b.example`},
		{zone: `a\056b.example`, name: `x.a\134056b.example`, refused: true},
		{zone: `a\b.example`, name: `x.a\134b.example`},
		{zone: `a\134b.example`, name: `x.a\b.example`},
		{zone: `\200.example`, name: `x.\200.example`},
		{zone: `\200.example`, name: `x.\201.example`, refused: true},
	}

	for _, action := range []driver.RecordChangeAction{driver.RecordCreate, driver.RecordUpsert} {
		for _, tc := range tests {
			t.Run(fmt.Sprintf("%s %s in %s", action, tc.name, tc.zone), func(t *testing.T) {
				m := newTestMock()
				z, err := m.CreateZone(ctx, driver.ZoneConfig{Name: tc.zone})
				requireNoError(t, err)

				first := change(driver.RecordCreate, driver.RecordConfig{Name: "txt." + tc.zone, Type: "TXT", TTL: 60, Values: []string{`"x"`}})
				err = m.ApplyRecordChanges(ctx, z.ID, []driver.RecordChange{first, change(action, aRecord(tc.name, "192.0.2.1"))})
				records, _ := m.ListRecords(ctx, z.ID)

				if !tc.refused {
					requireNoError(t, err)
					assertEqual(t, 2, len(records))

					return
				}

				want := "RRSet with DNS name " + tc.name + ". is not permitted in zone " + tc.zone + "."
				if !errors.IsFailedPrecondition(err) || errors.Message(err) != want {
					t.Fatalf("ApplyRecordChanges = %v, want FailedPrecondition %q", err, want)
				}

				assertEqual(t, 0, len(records))
			})
		}
	}
}

// TestDeleteRecordOutsideZone: a DELETE still says that the record set is not
// found.
func TestDeleteRecordOutsideZone(t *testing.T) {
	m := newTestMock()
	z := createTestZone(m)
	del := change(driver.RecordDelete, aRecord("www.other.org", "192.0.2.1"))

	err := m.ApplyRecordChanges(context.Background(), z.ID, []driver.RecordChange{del})
	if !errors.IsNotFound(err) {
		t.Fatalf("DELETE of a missing record set = %v, want NotFound", err)
	}
}
