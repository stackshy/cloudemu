package clouddns

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

func rrset(name, rtype, value string) driver.RecordConfig {
	return driver.RecordConfig{Name: name, Type: rtype, TTL: 60, Values: []string{value}}
}

func del(cfg driver.RecordConfig) driver.RecordChange {
	return driver.RecordChange{Action: driver.RecordDelete, Record: cfg}
}

func add(cfg driver.RecordConfig) driver.RecordChange {
	return driver.RecordChange{Action: driver.RecordCreate, Record: cfg}
}

// changeZone is a zone holding www.ex.com. A 192.0.2.1.
func changeZone(t *testing.T, m *Mock) string {
	t.Helper()

	zone, err := m.CreateZone(context.Background(), driver.ZoneConfig{Name: "z", DNSName: "ex.com."})
	if err != nil {
		t.Fatal(err)
	}

	if err = m.ApplyRecordChanges(context.Background(), zone.ID, []driver.RecordChange{add(rrset("www.ex.com.", "A", "192.0.2.1"))}); err != nil {
		t.Fatal(err)
	}

	return zone.ID
}

func TestApplyRecordChangesAllOrNothing(t *testing.T) {
	ctx := context.Background()
	www := rrset("www.ex.com.", "A", "192.0.2.1")
	stale := www
	stale.TTL = 300

	tests := []struct {
		name    string
		changes []driver.RecordChange
		code    func(error) bool
	}{
		{"missing deletion", []driver.RecordChange{del(rrset("gone.ex.com.", "A", "192.0.2.9")), add(rrset("new.ex.com.", "A", "192.0.2.2"))},
			cerrors.IsNotFound},
		{"deletion with another ttl", []driver.RecordChange{del(stale), add(rrset("new.ex.com.", "A", "192.0.2.2"))},
			func(err error) bool { return cerrors.ReasonOf(err) == driver.ReasonDeletionMismatch }},
		{"addition that exists", []driver.RecordChange{add(rrset("new.ex.com.", "A", "192.0.2.2")), add(rrset("www.ex.com.", "A", "192.0.2.3"))},
			cerrors.IsAlreadyExists},
		{"cname beside an A", []driver.RecordChange{add(rrset("new.ex.com.", "A", "192.0.2.2")), add(rrset("www.ex.com.", "CNAME", "other.ex.com."))},
			func(err error) bool {
				return cerrors.ReasonOf(err) == driver.ReasonCNAMEConflict && strings.Contains(err.Error(), "www.ex.com.") &&
					cerrors.IsFailedPrecondition(err)
			}},
		{"deletion after an addition", []driver.RecordChange{add(rrset("new.ex.com.", "A", "192.0.2.2")), del(www)},
			cerrors.IsInvalidArgument},
		{"upsert", []driver.RecordChange{add(rrset("new.ex.com.", "A", "192.0.2.2")),
			{Action: driver.RecordUpsert, Record: rrset("x.ex.com.", "A", "192.0.2.4")}}, cerrors.IsInvalidArgument},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			zoneID := changeZone(t, m)

			if err := m.ApplyRecordChanges(ctx, zoneID, tc.changes); !tc.code(err) {
				t.Fatalf("ApplyRecordChanges = %v", err)
			}

			if _, err := m.GetRecord(ctx, zoneID, "new.ex.com.", "A"); !cerrors.IsNotFound(err) {
				t.Fatalf("a refused change applied an addition: %v", err)
			}

			if rec, err := m.GetRecord(ctx, zoneID, "www.ex.com.", "A"); err != nil || rec.Values[0] != "192.0.2.1" {
				t.Fatalf("a refused change touched www: %v %+v", err, rec)
			}
		})
	}
}

func TestApplyRecordChangesReplace(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	zoneID := changeZone(t, m)

	// Replace www with a CNAME: deleting the A in the same change frees the name.
	err := m.ApplyRecordChanges(ctx, zoneID, []driver.RecordChange{
		del(rrset("www.ex.com.", "A", "192.0.2.1")), add(rrset("www.ex.com.", "CNAME", "api.ex.com.")),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = m.GetRecord(ctx, zoneID, "www.ex.com.", "CNAME"); err != nil {
		t.Fatalf("CNAME: %v", err)
	}

	if _, err = m.GetRecord(ctx, zoneID, "www.ex.com.", "A"); !cerrors.IsNotFound(err) {
		t.Fatalf("A still there: %v", err)
	}
}

// TestApplyRecordChangesConcurrent races changes that each swap the same token
// record set: they apply in one serial order, so exactly one wins and no
// refused change leaves a record set. Run with -race.
func TestApplyRecordChangesConcurrent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	zoneID := changeZone(t, m)

	const racers = 32

	token := rrset("token.ex.com.", "A", "198.51.100.1")
	if err := m.ApplyRecordChanges(ctx, zoneID, []driver.RecordChange{add(token)}); err != nil {
		t.Fatal(err)
	}

	errs := make([]error, racers)
	start := make(chan struct{})

	var wg sync.WaitGroup

	for i := range racers {
		wg.Go(func() {
			<-start

			errs[i] = m.ApplyRecordChanges(ctx, zoneID, []driver.RecordChange{
				del(token),
				add(rrset("token.ex.com.", "A", fmt.Sprintf("203.0.113.%d", i+1))),
				add(rrset(fmt.Sprintf("racer-%d.ex.com.", i), "A", "192.0.2.10")),
			})
		})
	}

	close(start)
	wg.Wait()

	winner := -1

	for i, err := range errs {
		_, gerr := m.GetRecord(ctx, zoneID, fmt.Sprintf("racer-%d.ex.com.", i), "A")

		switch {
		case err == nil && winner >= 0:
			t.Fatalf("changes %d and %d both applied", winner, i)
		case err == nil:
			winner = i
		case !cerrors.IsFailedPrecondition(err):
			t.Fatalf("change %d refused with %v, want FailedPrecondition", i, err)
		case gerr == nil:
			t.Fatalf("refused change %d left its record set", i)
		}
	}

	rec, err := m.GetRecord(ctx, zoneID, "token.ex.com.", "A")
	if err != nil || winner < 0 || rec.Values[0] != fmt.Sprintf("203.0.113.%d", winner+1) {
		t.Fatalf("winner %d, token %+v, %v", winner, rec, err)
	}
}

// TestDeleteZoneConcurrentWithChange races DeleteZone against a change adding a
// record set: either the change wins and the zone stays with it, or the zone
// goes and the change finds no zone. Run with -race.
func TestDeleteZoneConcurrentWithChange(t *testing.T) {
	ctx := context.Background()

	for range 50 {
		m := newTestMock()

		zone, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z", DNSName: "ex.com."})
		if err != nil {
			t.Fatal(err)
		}

		var changeErr, deleteErr error

		var wg sync.WaitGroup

		wg.Go(func() {
			changeErr = m.ApplyRecordChanges(ctx, zone.ID, []driver.RecordChange{add(rrset("www.ex.com.", "A", "192.0.2.1"))})
		})
		wg.Go(func() { deleteErr = m.DeleteZone(ctx, zone.ID) })
		wg.Wait()

		_, zerr := m.GetZone(ctx, zone.ID)

		switch {
		case changeErr == nil && (deleteErr == nil || zerr != nil):
			t.Fatalf("change applied but the zone was deleted: delete %v", deleteErr)
		case changeErr != nil && (!cerrors.IsNotFound(changeErr) || deleteErr != nil):
			t.Fatalf("change %v, delete %v", changeErr, deleteErr)
		}
	}
}

// TestRecordSetErrorsNameNoZoneID: the zone id is the emulator's own key. An
// error about a record set names the record set and its type instead.
func TestRecordSetErrorsNameNoZoneID(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	zoneID := changeZone(t, m)

	www, gone := rrset("www.ex.com.", "A", "192.0.2.1"), rrset("gone.ex.com.", "A", "192.0.2.1")
	www.ZoneID, gone.ZoneID = zoneID, zoneID

	const (
		exists   = `resource record set "www.ex.com." of type "A" already exists`
		notFound = `resource record set "gone.ex.com." of type "A" not found`
	)

	_, createErr := m.CreateRecord(ctx, www)
	_, updateErr := m.UpdateRecord(ctx, gone)
	_, getErr := m.GetRecord(ctx, zoneID, "gone.ex.com.", "A")

	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"addition": {m.ApplyRecordChanges(ctx, zoneID, []driver.RecordChange{add(www)}), exists},
		"create":   {createErr, exists},
		"deletion": {m.ApplyRecordChanges(ctx, zoneID, []driver.RecordChange{del(gone)}), notFound},
		"change":   {m.ApplyChange(ctx, zoneID, []driver.RecordInfo{{Name: "gone.ex.com.", Type: "A"}}, nil), notFound},
		"update":   {updateErr, notFound},
		"get":      {getErr, notFound},
		"delete":   {m.DeleteRecord(ctx, zoneID, "gone.ex.com.", "A"), notFound},
	} {
		if got := cerrors.Message(tc.err); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
