package privatedns_test

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/providers/azure/privatedns"
	"github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	rg   = "rg-1"
	zone = "example.internal"
)

func newMock() *privatedns.Mock {
	return privatedns.New(config.NewOptions())
}

func requireNoError(t *testing.T, err error, msg string) {
	t.Helper()

	if err != nil {
		t.Fatalf("%s: %v", msg, err)
	}
}

func boolPtr(b bool) *bool { return &b }

func int64Ptr(n int64) *int64 { return &n }

// requireRecordSetUnchanged compares a record set read after a refused
// change with the one read before it: type, name, TTL and the full record
// data must be identical.
func requireRecordSetUnchanged(t *testing.T, want, got *driver.RecordSet, what string) {
	t.Helper()

	if got.RecordType != want.RecordType || got.Name != want.Name {
		t.Errorf("%s after refused delete = %s/%s, want unchanged %s/%s", what, got.RecordType, got.Name, want.RecordType, want.Name)
	}

	if (want.TTL == nil) != (got.TTL == nil) || (want.TTL != nil && got.TTL != nil && *got.TTL != *want.TTL) {
		t.Errorf("%s ttl after refused delete = %v, want unchanged %v", what, got.TTL, want.TTL)
	}

	if !reflect.DeepEqual(got.RecordData, want.RecordData) {
		t.Errorf("%s record data after refused delete = %v, want unchanged %v", what, got.RecordData, want.RecordData)
	}
}

// TestZoneSeedsSOA proves creating a zone seeds the apex SOA record set, so the
// computed numberOfRecordSets starts at 1.
func TestZoneSeedsSOA(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	stored, created, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	if !created {
		t.Fatal("created = false, want true")
	}

	if stored.NumberOfRecordSets != 1 {
		t.Errorf("numberOfRecordSets = %d, want 1 (auto-SOA)", stored.NumberOfRecordSets)
	}

	soa, err := m.GetRecordSet(ctx, rg, zone, driver.RecordTypeSOA, "@")
	requireNoError(t, err, "get seeded SOA")

	if soa.RecordType != driver.RecordTypeSOA {
		t.Errorf("seeded record type = %q, want SOA", soa.RecordType)
	}
}

// TestCreatePrivateZoneIfAbsent proves that of several creates at once exactly
// one gets the zone, and that a zone of the same name in another resource group
// does not count.
func TestCreatePrivateZoneIfAbsent(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	errs := make([]error, 10)

	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, errs[i] = m.CreatePrivateZoneIfAbsent(ctx, rg, zone, driver.PrivateZone{})
		}()
	}

	wg.Wait()

	created := 0

	for _, err := range errs {
		if err == nil {
			created++
			continue
		}

		if code := cerrors.GetCode(err); code != cerrors.Aborted {
			t.Errorf("refused create: code = %v, want Aborted", code)
		}
	}

	if created != 1 {
		t.Errorf("created = %d, want 1", created)
	}

	stored, err := m.CreatePrivateZoneIfAbsent(ctx, "other", zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone in another resource group")

	if stored.NumberOfRecordSets != 1 {
		t.Errorf("numberOfRecordSets = %d, want 1 (auto-SOA)", stored.NumberOfRecordSets)
	}
}

// TestCreateRecordSetIfAbsent: of many creates at the same time one succeeds,
// and its data stays. One of another type does not count, and a zone that is
// not there is refused.
func TestCreateRecordSetIfAbsent(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	aRecord := func(i int) map[string]any {
		return map[string]any{"aRecords": []any{map[string]any{"ipv4Address": "10.0.0." + strconv.Itoa(i)}}}
	}

	errs := make([]error, 10)

	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, errs[i] = m.CreateRecordSetIfAbsent(ctx, rg, zone, "A", "www", driver.RecordSet{RecordData: aRecord(i)})
		}()
	}

	wg.Wait()

	created, winner := 0, 0

	for i, err := range errs {
		if err == nil {
			created++
			winner = i

			continue
		}

		if code := cerrors.GetCode(err); code != cerrors.Aborted {
			t.Errorf("refused create: code = %v, want Aborted", code)
		}
	}

	if created != 1 {
		t.Errorf("created = %d, want 1", created)
	}

	txt := map[string]any{"txtRecords": []any{map[string]any{"value": []any{"hello"}}}}

	_, err = m.CreateRecordSetIfAbsent(ctx, rg, zone, "TXT", "www", driver.RecordSet{RecordData: txt})
	requireNoError(t, err, "create a record set of another type")

	for recordType, want := range map[string]map[string]any{"A": aRecord(winner), "TXT": txt} {
		got, err := m.GetRecordSet(ctx, rg, zone, recordType, "www")
		requireNoError(t, err, "get the "+recordType+" record set")

		if got.RecordType != recordType || !reflect.DeepEqual(got.RecordData, want) {
			t.Errorf("stored %s record set = %s %v, want %v", recordType, got.RecordType, got.RecordData, want)
		}
	}

	_, err = m.CreateRecordSetIfAbsent(ctx, rg, "other.internal", "A", "www", driver.RecordSet{})
	if code := cerrors.GetCode(err); code != cerrors.NotFound {
		t.Errorf("create in a missing zone: code = %v, want NotFound", code)
	}
}

// TestZoneCounts proves numberOfVirtualNetworkLinks and
// numberOfVirtualNetworkLinksWithRegistration are computed from the live links.
func TestZoneCounts(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "link-reg",
		driver.VirtualNetworkLink{RegistrationEnabled: boolPtr(true)})
	requireNoError(t, err, "create link-reg")

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "link-noreg",
		driver.VirtualNetworkLink{RegistrationEnabled: boolPtr(false)})
	requireNoError(t, err, "create link-noreg")

	got, err := m.GetPrivateZone(ctx, rg, zone)
	requireNoError(t, err, "get zone")

	if got.NumberOfVirtualNetworkLinks != 2 {
		t.Errorf("numberOfVirtualNetworkLinks = %d, want 2", got.NumberOfVirtualNetworkLinks)
	}

	if got.NumberOfVirtualNetworkLinksWithRegistration != 1 {
		t.Errorf("numberOfVirtualNetworkLinksWithRegistration = %d, want 1",
			got.NumberOfVirtualNetworkLinksWithRegistration)
	}
}

// TestLinkRegistrationFalseRoundTrips proves an explicit false registration flag
// is preserved distinctly (not swallowed to nil/true).
func TestLinkRegistrationFalseRoundTrips(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "link-1",
		driver.VirtualNetworkLink{RegistrationEnabled: boolPtr(false), VirtualNetworkID: "/vnets/v1"})
	requireNoError(t, err, "create link")

	got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "link-1")
	requireNoError(t, err, "get link")

	if got.RegistrationEnabled == nil {
		t.Fatal("registrationEnabled = nil, want explicit false")
	}

	if *got.RegistrationEnabled {
		t.Error("registrationEnabled = true, want false")
	}

	if got.VirtualNetworkID != "/vnets/v1" {
		t.Errorf("virtualNetworkID = %q, want /vnets/v1", got.VirtualNetworkID)
	}
}

// TestLinkRequiresZone proves a link write against a missing zone is NotFound.
func TestLinkRequiresZone(t *testing.T) {
	m := newMock()

	_, _, err := m.CreateOrUpdateVirtualNetworkLink(context.Background(), rg, "absent", "link-1",
		driver.VirtualNetworkLink{})
	if !cerrors.IsNotFound(err) {
		t.Errorf("err = %v, want NotFound", err)
	}
}

// TestRecordRoundTrip proves a record set's ttl and generic record data survive.
func TestRecordRoundTrip(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	data := map[string]any{"aRecords": []any{map[string]any{"ipv4Address": "10.0.0.1"}}}
	_, created, err := m.CreateOrUpdateRecordSet(ctx, rg, zone, driver.RecordTypeA, "www",
		driver.RecordSet{TTL: int64Ptr(300), RecordData: data})
	requireNoError(t, err, "create record")

	if !created {
		t.Fatal("created = false, want true")
	}

	got, err := m.GetRecordSet(ctx, rg, zone, "a", "www") // case-insensitive type
	requireNoError(t, err, "get record")

	if got.TTL == nil || *got.TTL != 300 {
		t.Errorf("ttl = %v, want 300", got.TTL)
	}

	if got.RecordType != driver.RecordTypeA {
		t.Errorf("record type = %q, want A", got.RecordType)
	}
}

// TestDeleteZoneCascades proves Azure semantics: deleting a zone that
// still has a virtual network link is refused (FailedPrecondition) and
// leaves the zone, the link and every record set (contents included)
// intact; after the link is removed the delete succeeds and cascades to
// the zone's records.
func TestDeleteZoneCascades(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "link-1",
		driver.VirtualNetworkLink{VirtualNetworkID: "/vnets/v1"})
	requireNoError(t, err, "create link")

	_, _, err = m.CreateOrUpdateRecordSet(ctx, rg, zone, driver.RecordTypeA, "www",
		driver.RecordSet{TTL: int64Ptr(300), RecordData: map[string]any{
			"aRecords": []any{map[string]any{"ipv4Address": "10.0.0.1"}},
		}})
	requireNoError(t, err, "create A record")

	// Snapshot the records as stored before the refused delete, so the
	// post-refusal reads below can prove contents (not just existence)
	// were left exactly as they were.
	soaBefore, err := m.GetRecordSet(ctx, rg, zone, driver.RecordTypeSOA, "@")
	requireNoError(t, err, "get SOA before refused delete")

	aBefore, err := m.GetRecordSet(ctx, rg, zone, driver.RecordTypeA, "www")
	requireNoError(t, err, "get A record before refused delete")

	if err = m.DeletePrivateZone(ctx, rg, zone); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("delete zone with link = %v, want FailedPrecondition", err)
	}

	got, err := m.GetPrivateZone(ctx, rg, zone)
	requireNoError(t, err, "zone survives refused delete")

	if got.NumberOfVirtualNetworkLinks != 1 {
		t.Errorf("links after refused delete = %d, want 1", got.NumberOfVirtualNetworkLinks)
	}

	linkGot, err := m.GetVirtualNetworkLink(ctx, rg, zone, "link-1")
	requireNoError(t, err, "link after refused delete")

	if linkGot.VirtualNetworkID != "/vnets/v1" {
		t.Errorf("link virtualNetworkID after refused delete = %q, want unchanged /vnets/v1", linkGot.VirtualNetworkID)
	}

	soaAfter, err := m.GetRecordSet(ctx, rg, zone, driver.RecordTypeSOA, "@")
	requireNoError(t, err, "SOA after refused delete")
	requireRecordSetUnchanged(t, soaBefore, soaAfter, "SOA")

	aAfter, err := m.GetRecordSet(ctx, rg, zone, driver.RecordTypeA, "www")
	requireNoError(t, err, "A record after refused delete")
	requireRecordSetUnchanged(t, aBefore, aAfter, "A record")

	requireNoError(t, m.DeleteVirtualNetworkLink(ctx, rg, zone, "link-1"), "delete link")
	requireNoError(t, m.DeletePrivateZone(ctx, rg, zone), "delete zone once unlinked")

	if _, err = m.GetRecordSet(ctx, rg, zone, driver.RecordTypeSOA, "@"); !cerrors.IsNotFound(err) {
		t.Errorf("SOA after allowed delete = %v, want NotFound", err)
	}
}

// TestDeleteZoneConcurrentExactOneSucceeds proves parallel deletes of one
// zone settle exactly one winner: every other caller gets NotFound rather
// than a second success (the remove itself is what arbitrates).
func TestDeleteZoneConcurrentExactOneSucceeds(t *testing.T) {
	ctx := context.Background()

	for round := range 25 {
		m := newMock()

		_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
		requireNoError(t, err, "create zone")

		const deleters = 20

		errs := make([]error, deleters)

		var wg sync.WaitGroup

		start := make(chan struct{})

		for i := range deleters {
			wg.Add(1)

			go func() {
				defer wg.Done()
				<-start
				errs[i] = m.DeletePrivateZone(ctx, rg, zone)
			}()
		}

		close(start)
		wg.Wait()

		succeeded, notFound := 0, 0

		for i, err := range errs {
			switch {
			case err == nil:
				succeeded++
			case cerrors.IsNotFound(err):
				notFound++
			default:
				t.Errorf("round %d deleter %d: unexpected error %v", round, i, err)
			}
		}

		if succeeded != 1 || notFound != deleters-1 {
			t.Fatalf("round %d: successes = %d, notFound = %d, want 1 and %d",
				round, succeeded, notFound, deleters-1)
		}
	}
}

// TestDeleteZoneAndLinkCreateRaceInvariant proves a link created
// concurrently with a zone delete can never slip past it: either the delete
// is refused and every created link is really stored under the surviving
// zone, or the delete succeeds and no link exists afterwards.
func TestDeleteZoneAndLinkCreateRaceInvariant(t *testing.T) {
	ctx := context.Background()

	for round := range 25 {
		m := newMock()

		_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
		requireNoError(t, err, "create zone")

		const creators = 10

		linkErrs := make([]error, creators)

		var deleteErr error

		var wg sync.WaitGroup

		start := make(chan struct{})

		wg.Add(1)

		go func() {
			defer wg.Done()
			<-start
			deleteErr = m.DeletePrivateZone(ctx, rg, zone)
		}()

		for i := range creators {
			wg.Add(1)

			go func() {
				defer wg.Done()
				<-start
				_, _, linkErrs[i] = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "link-"+strconv.Itoa(i), driver.VirtualNetworkLink{})
			}()
		}

		close(start)
		wg.Wait()

		links, err := m.ListVirtualNetworkLinks(ctx, rg, zone)
		requireNoError(t, err, "list links")

		if deleteErr == nil {
			if _, err := m.GetPrivateZone(ctx, rg, zone); !cerrors.IsNotFound(err) {
				t.Errorf("round %d: delete succeeded but zone = %v", round, err)
			}

			if len(links) != 0 {
				t.Errorf("round %d: delete succeeded but %d links remain", round, len(links))
			}

			for i, err := range linkErrs {
				if err == nil {
					t.Errorf("round %d: link %d created successfully yet zone delete succeeded", round, i)
				}
			}

			continue
		}

		if !cerrors.IsFailedPrecondition(deleteErr) {
			t.Fatalf("round %d: delete error = %v, want FailedPrecondition", round, deleteErr)
		}

		if _, err := m.GetPrivateZone(ctx, rg, zone); err != nil {
			t.Errorf("round %d: delete refused but zone = %v", round, err)
		}

		for i, err := range linkErrs {
			if err != nil {
				continue
			}

			if _, err := m.GetVirtualNetworkLink(ctx, rg, zone, "link-"+strconv.Itoa(i)); err != nil {
				t.Errorf("round %d: link %d created but missing afterwards: %v", round, i, err)
			}
		}
	}
}

// TestPurgeDeletesZoneWithLinks proves purging a resource group still
// removes its zones together with their virtual network links, even
// though a plain zone delete refuses while links remain.
func TestPurgeDeletesZoneWithLinks(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "link-1", driver.VirtualNetworkLink{})
	requireNoError(t, err, "create link")

	requireNoError(t, m.Purge(ctx, scope.Scope{ResourceGroup: rg}), "purge resource group")

	if _, err = m.GetPrivateZone(ctx, rg, zone); !cerrors.IsNotFound(err) {
		t.Errorf("zone after purge = %v, want NotFound", err)
	}

	if _, err = m.GetVirtualNetworkLink(ctx, rg, zone, "link-1"); !cerrors.IsNotFound(err) {
		t.Errorf("link after purge = %v, want NotFound", err)
	}
}

// TestListRecordSetsByType filters to one record type; ListRecordSets returns all.
func TestListRecordSetsByType(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	_, _, err = m.CreateOrUpdateRecordSet(ctx, rg, zone, driver.RecordTypeA, "a1", driver.RecordSet{})
	requireNoError(t, err, "create A")

	aRecs, err := m.ListRecordSetsByType(ctx, rg, zone, driver.RecordTypeA)
	requireNoError(t, err, "list by type A")

	if len(aRecs) != 1 {
		t.Errorf("A records = %d, want 1", len(aRecs))
	}

	all, err := m.ListRecordSets(ctx, rg, zone)
	requireNoError(t, err, "list all")

	if len(all) != 2 { // seeded SOA + the A record
		t.Errorf("all records = %d, want 2 (SOA + A)", len(all))
	}
}

type noNetworks struct{}

func (noNetworks) HasVirtualNetwork(string) bool { return false }

func TestLinkNeedsTheNetwork(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	m.SetNetworks(noNetworks{})

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, "rg", "z.test", driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, "rg", "z.test", "l", driver.VirtualNetworkLink{VirtualNetworkID: "/x/ghost"})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Errorf("link to a missing network = %v, want %s", err, driver.ReasonInvalidReference)
	}
}

// mutableNetworks answers HasVirtualNetwork from a mutable set, invoking
// onCall (when set) before answering call number n for an id: the hook may
// mutate the set or land a concurrent link write, so a test can delete a
// network (or rewrite the link) between a create's two reference checks.
type mutableNetworks struct {
	mu      sync.Mutex
	present map[string]bool
	calls   map[string]int
	onCall  func(id string, call int)
}

func (n *mutableNetworks) HasVirtualNetwork(id string) bool {
	n.mu.Lock()

	if n.calls == nil {
		n.calls = map[string]int{}
	}

	n.calls[id]++

	call := n.calls[id]
	hook := n.onCall

	n.mu.Unlock()

	if hook != nil {
		hook(id, call)
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	return n.present[id]
}

func (n *mutableNetworks) add(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.present[id] = true
}

func (n *mutableNetworks) remove(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()

	delete(n.present, id)
}

// TestRefusedLinkUpdateKeepsPreviousLink proves a PUT that is refused by the
// post-store reference re-check (its new network was deleted while the PUT
// was in flight) restores the link it overwrote, instead of losing it.
func TestRefusedLinkUpdateKeepsPreviousLink(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID:    vnetA,
		RegistrationEnabled: boolPtr(false),
		Tags:                map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to A")

	nets := &mutableNetworks{present: map[string]bool{vnetA: true, vnetB: true}}
	nets.onCall = func(id string, call int) {
		// Call 1 is the pre-store check, call 2 the post-store re-check.
		if id == vnetB && call == 2 {
			delete(nets.present, vnetB)
		}
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
		Tags:             map[string]string{"orig": "no"},
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("update link to deleted B = %v, want %s", err, driver.ReasonInvalidReference)
	}

	got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l")
	requireNoError(t, err, "get link after refused update")

	if got.VirtualNetworkID != vnetA || got.Tags["orig"] != "yes" {
		t.Errorf("link after refused update = %+v, want the previous link to A intact", got)
	}

	if got.RegistrationEnabled == nil || *got.RegistrationEnabled {
		t.Errorf("link registration after refused update = %v, want explicit false", got.RegistrationEnabled)
	}
}

// TestRefusedLinkUpdateRemovesRestoredLinkToDeletedNetwork proves the
// restored previous link is itself re-checked: when its network was deleted
// while the refused PUT temporarily pointed the link at another network,
// the restored link goes away instead of pointing at a dead network.
func TestRefusedLinkUpdateRemovesRestoredLinkToDeletedNetwork(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetA,
		Tags:             map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to A")

	nets := &mutableNetworks{present: map[string]bool{vnetA: true, vnetB: true}}
	nets.onCall = func(id string, call int) {
		if id == vnetB && call == 2 {
			delete(nets.present, vnetB)
			delete(nets.present, vnetA)
		}
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
		Tags:             map[string]string{"orig": "no"},
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("update link to deleted B = %v, want %s", err, driver.ReasonInvalidReference)
	}

	if _, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l"); !cerrors.IsNotFound(err) {
		t.Errorf("restored link to deleted A still stored: %v", err)
	}
}

// TestRefusedLinkCreateKeepsNewerWrite proves the rollback of a refused
// create undoes only its own write: a newer write of the same link (to the
// same, recreated network) that landed while the refused create was between
// its store and its re-check survives the rollback.
func TestRefusedLinkCreateKeepsNewerWrite(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const vnetB = "/vnets/b"

	nets := &mutableNetworks{present: map[string]bool{vnetB: true}}

	var hookErr error

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		// The post-store re-check of the outer PUT: another caller lands a
		// newer write of the same link to the same network first (its own
		// checks still see the network), then the network is deleted, so
		// the outer re-check below answers false.
		_, _, hookErr = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
			VirtualNetworkID: vnetB,
			Tags:             map[string]string{"gen": "newer"},
		})
		delete(nets.present, vnetB)
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
		Tags:             map[string]string{"gen": "outer"},
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("create link = %v, want %s", err, driver.ReasonInvalidReference)
	}

	requireNoError(t, hookErr, "newer concurrent write")

	got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l")
	requireNoError(t, err, "get link after refused create")

	if got.Tags["gen"] != "newer" {
		t.Errorf("link after refused create = %+v, want the newer write intact", got)
	}
}

// TestRefusedUpdateRollbackAfterSweepAndCallerDelete proves a stale sweep
// marker cannot resurrect a link: W1's refused update (L0→A overwritten by
// L→B) is stuck before its rollback when a sweep removes its write, a newer
// caller recreates the link, and the caller deletes it again — W1's
// rollback must then leave the link deleted, not restore L0.
func TestRefusedUpdateRollbackAfterSweepAndCallerDelete(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetA,
		Tags:             map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to A")

	nets := &mutableNetworks{present: map[string]bool{vnetA: true, vnetB: true}}

	var sweepErr, writeErr, deleteErr error

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		// W1's post-store re-check: the vnet B delete sweeps W1's write,
		// a newer caller recreates the link (to B, back in presence for
		// its own checks), and the caller deletes it again. Only then
		// does the re-check answer false.
		if !m.DeleteVirtualNetworkLinkMatching(ctx, rg, zone, "l", func(vnetID string) bool {
			return strings.EqualFold(vnetID, vnetB)
		}) {
			sweepErr = errors.New("sweep did not remove the link")
		}

		_, _, writeErr = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
			VirtualNetworkID: vnetB,
			Tags:             map[string]string{"gen": "newer"},
		})

		deleteErr = m.DeleteVirtualNetworkLink(ctx, rg, zone, "l")

		delete(nets.present, vnetB)
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
		Tags:             map[string]string{"orig": "no"},
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("update link to deleted B = %v, want %s", err, driver.ReasonInvalidReference)
	}

	requireNoError(t, sweepErr, "sweep of W1 write")
	requireNoError(t, writeErr, "newer write")
	requireNoError(t, deleteErr, "caller delete")

	if got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l"); !cerrors.IsNotFound(err) {
		t.Errorf("link after W1 rollback = %+v, %v; want deleted (no resurrection of the previous link)", got, err)
	}
}

// TestRefusedUpdateRollbackAfterSweepRestoresPrevious proves the legitimate
// swept rollback still works: when the sweep removes a refused update's own
// write and nothing writes the link again, the rollback restores the
// previous link.
func TestRefusedUpdateRollbackAfterSweepRestoresPrevious(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetA,
		Tags:             map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to A")

	nets := &mutableNetworks{present: map[string]bool{vnetA: true, vnetB: true}}

	var swept bool

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		swept = m.DeleteVirtualNetworkLinkMatching(ctx, rg, zone, "l", func(vnetID string) bool {
			return strings.EqualFold(vnetID, vnetB)
		})
		delete(nets.present, vnetB)
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
		Tags:             map[string]string{"orig": "no"},
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("update link to deleted B = %v, want %s", err, driver.ReasonInvalidReference)
	}

	if !swept {
		t.Fatal("sweep did not remove the refused update's write")
	}

	got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l")
	requireNoError(t, err, "get link after swept refused update")

	if got.VirtualNetworkID != vnetA || got.Tags["orig"] != "yes" {
		t.Errorf("link after swept refused update = %+v, want the previous link to A restored", got)
	}
}

// TestDeleteVirtualNetworkLinkMatching proves the conditional delete removes
// a link only while its current network still matches: a link rewritten to
// another network after the caller listed it survives.
func TestDeleteVirtualNetworkLinkMatching(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	matchA := func(id string) bool { return strings.EqualFold(id, "/vnets/a") }

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: "/vnets/a",
	})
	requireNoError(t, err, "create link")

	generation := m.Generation()

	if m.DeleteVirtualNetworkLinkMatching(ctx, rg, zone, "l", func(id string) bool {
		return strings.EqualFold(id, "/vnets/b")
	}) {
		t.Error("matching delete removed a link pointing at another network")
	}

	if _, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l"); err != nil {
		t.Fatalf("link after non-matching delete: %v", err)
	}

	if !m.DeleteVirtualNetworkLinkMatching(ctx, rg, zone, "l", matchA) {
		t.Fatal("matching delete did not remove the link to A")
	}

	if _, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l"); !cerrors.IsNotFound(err) {
		t.Errorf("link after matching delete still stored: %v", err)
	}

	if m.Generation() <= generation {
		t.Error("matching delete did not advance the generation")
	}

	if m.DeleteVirtualNetworkLinkMatching(ctx, rg, zone, "l", matchA) {
		t.Error("matching delete removed an already-gone link")
	}
}

func TestLinkConflicts(t *testing.T) {
	const other = "other.test"

	link := func(network string, registration bool) driver.VirtualNetworkLink {
		return driver.VirtualNetworkLink{VirtualNetworkID: network, RegistrationEnabled: boolPtr(registration)}
	}

	tests := []struct {
		name    string
		zone    string
		link    string
		body    driver.VirtualNetworkLink
		refused bool
	}{
		{"same link again", zone, "first", link("/vnets/v1", true), false},
		{"same link in other letter case", zone, "FIRST", link("/VNETS/V1", true), false},
		{"second link to the zone", zone, "second", link("/vnets/v1", false), true},
		{"second link to the zone, id in other letter case", zone, "second", link("/VNETS/V1", false), true},
		{"second registration zone", other, "second", link("/vnets/v1", true), true},
		{"second registration zone, id in other letter case", other, "second", link("/VNETS/V1", true), true},
		{"second zone without registration", other, "second", link("/vnets/v1", false), false},
		{"second registration network of the zone", zone, "second", link("/vnets/v2", true), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			m := newMock()

			for _, z := range []string{zone, other} {
				_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, z, driver.PrivateZone{})
				requireNoError(t, err, "create zone")
			}

			_, _, err := m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "first", link("/vnets/v1", true))
			requireNoError(t, err, "create first link")

			_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, tt.zone, tt.link, tt.body)
			if !tt.refused {
				requireNoError(t, err, "create link")
				return
			}

			if cerrors.ReasonOf(err) != driver.ReasonLinkConflict {
				t.Errorf("create link = %v, want %s", err, driver.ReasonLinkConflict)
			}

			if _, err := m.GetVirtualNetworkLink(ctx, rg, tt.zone, tt.link); !cerrors.IsNotFound(err) {
				t.Errorf("get refused link = %v, want NotFound", err)
			}
		})
	}
}

func TestUpdateLinkToSecondRegistrationZone(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	for z, registration := range map[string]bool{zone: true, "other.test": false} {
		_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, z, driver.PrivateZone{})
		requireNoError(t, err, "create zone")

		_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, z, "l", driver.VirtualNetworkLink{
			VirtualNetworkID: "/vnets/v1", RegistrationEnabled: boolPtr(registration),
		})
		requireNoError(t, err, "create link")
	}

	enable := driver.VirtualNetworkLinkUpdate{RegistrationEnabled: boolPtr(true)}

	_, err := m.UpdateVirtualNetworkLink(ctx, rg, "other.test", "l", enable)
	if cerrors.ReasonOf(err) != driver.ReasonLinkConflict {
		t.Errorf("enable registration = %v, want %s", err, driver.ReasonLinkConflict)
	}

	got, err := m.GetVirtualNetworkLink(ctx, rg, "other.test", "l")
	requireNoError(t, err, "get link")

	if *got.RegistrationEnabled {
		t.Error("the refused update enabled registration")
	}

	_, err = m.UpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLinkUpdate{RegistrationEnabled: boolPtr(false)})
	requireNoError(t, err, "disable registration in the first zone")

	_, err = m.UpdateVirtualNetworkLink(ctx, rg, "other.test", "l", enable)
	requireNoError(t, err, "enable registration after the first zone gave it up")
}

func TestUpdateVirtualNetworkLink(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	if _, err := m.UpdateVirtualNetworkLink(ctx, rg, zone, "missing", driver.VirtualNetworkLinkUpdate{
		RegistrationEnabled: boolPtr(false),
	}); !cerrors.IsNotFound(err) {
		t.Fatalf("update missing link err = %v, want NotFound", err)
	}

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "link-1", driver.VirtualNetworkLink{
		RegistrationEnabled: boolPtr(true),
		VirtualNetworkID:    "/vnets/v1",
		Tags:                map[string]string{"env": "prod"},
	})
	requireNoError(t, err, "create link")

	// Update registrationEnabled only: preserves tags and vnet ID.
	updated, err := m.UpdateVirtualNetworkLink(ctx, rg, zone, "link-1", driver.VirtualNetworkLinkUpdate{
		RegistrationEnabled: boolPtr(false),
	})
	requireNoError(t, err, "update registrationEnabled")

	if updated.RegistrationEnabled == nil || *updated.RegistrationEnabled {
		t.Errorf("registrationEnabled = %v, want false", updated.RegistrationEnabled)
	}

	if updated.Tags["env"] != "prod" {
		t.Errorf("tags = %v, want {env:prod}", updated.Tags)
	}

	if updated.VirtualNetworkID != "/vnets/v1" {
		t.Errorf("virtualNetworkID = %q, want /vnets/v1", updated.VirtualNetworkID)
	}

	// Update tags only: replaces tags wholesale, preserves registrationEnabled=false.
	newTags := map[string]string{"env": "dev"}
	updated, err = m.UpdateVirtualNetworkLink(ctx, rg, zone, "link-1", driver.VirtualNetworkLinkUpdate{
		Tags: newTags,
	})
	requireNoError(t, err, "update tags")

	newTags["env"] = "mutated"

	if updated.Tags["env"] != "dev" || len(updated.Tags) != 1 {
		t.Errorf("tags = %v, want {env:dev}", updated.Tags)
	}

	if updated.RegistrationEnabled == nil || *updated.RegistrationEnabled {
		t.Errorf("registrationEnabled after tags update = %v, want false", updated.RegistrationEnabled)
	}
}

func TestUpdateRecordSet(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	if _, err := m.UpdateRecordSet(ctx, rg, zone, driver.RecordTypeA, "missing", driver.RecordSetUpdate{
		TTL: int64Ptr(30),
	}); !cerrors.IsNotFound(err) {
		t.Fatalf("update missing record err = %v, want NotFound", err)
	}

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	data := map[string]any{"aRecords": []any{map[string]any{"ipv4Address": "10.0.0.1"}}}
	_, _, err = m.CreateOrUpdateRecordSet(ctx, rg, zone, driver.RecordTypeA, "web", driver.RecordSet{
		TTL:        int64Ptr(300),
		RecordData: data,
	})
	requireNoError(t, err, "create record")

	// Update TTL only: preserves aRecords.
	updated, err := m.UpdateRecordSet(ctx, rg, zone, driver.RecordTypeA, "web", driver.RecordSetUpdate{
		TTL: int64Ptr(30),
	})
	requireNoError(t, err, "update ttl")

	if updated.TTL == nil || *updated.TTL != 30 {
		t.Errorf("ttl = %v, want 30", updated.TTL)
	}

	if _, ok := updated.RecordData["aRecords"]; !ok {
		t.Error("ttl-only update dropped aRecords")
	}

	// Bad IP address is rejected without mutating stored record.
	_, err = m.UpdateRecordSet(ctx, rg, zone, driver.RecordTypeA, "web", driver.RecordSetUpdate{
		TTL:        int64Ptr(999),
		RecordData: map[string]any{"aRecords": []any{map[string]any{"ipv4Address": "not-an-ip"}}},
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bad IP update err = %v, want InvalidArgument", err)
	}

	got, err := m.GetRecordSet(ctx, rg, zone, driver.RecordTypeA, "web")
	requireNoError(t, err, "get record after failed update")

	if got.TTL == nil || *got.TTL != 30 {
		t.Errorf("failed update mutated ttl to %v, want 30", got.TTL)
	}
}

// TestOverlappingRefusedCreatesRestoreAbsent proves two overlapping refused
// writes restore the state before the oldest of them: W1 creates the link
// (to B), W2 overwrites it (to C) while W1 is still in flight, then W1 is
// refused first. Its rollback must hand its previous (absent) to W2 instead
// of touching the stored link, so W2's later refusal removes the link
// rather than restoring W1's provisional value.
func TestOverlappingRefusedCreatesRestoreAbsent(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetB = "/vnets/b"
		vnetC = "/vnets/c"
	)

	nets := &mutableNetworks{present: map[string]bool{vnetB: true, vnetC: true}}

	w1Stored := make(chan struct{})
	allowW1 := make(chan struct{})
	startW2 := make(chan struct{})
	w2Stored := make(chan struct{})
	allowW2 := make(chan struct{})

	nets.onCall = func(id string, call int) {
		switch {
		case id == vnetB && call == 2:
			// W1's post-store re-check: hold it until W2's write is in
			// flight, then answer false (its network is gone).
			close(w1Stored)
			<-allowW1
			nets.remove(vnetB)
		case id == vnetC && call == 2:
			// W2's post-store re-check: signal the store landed, then
			// hold until the test lets it answer (C gone by then).
			close(w2Stored)
			<-allowW2
		}
	}
	m.SetNetworks(nets)

	put := func(vnetID, gen string) error {
		_, _, err := m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
			VirtualNetworkID: vnetID,
			Tags:             map[string]string{"gen": gen},
		})

		return err
	}

	w1Done := make(chan error, 1)
	w2Done := make(chan error, 1)

	go func() { w1Done <- put(vnetB, "w1") }()

	go func() {
		<-startW2
		w2Done <- put(vnetC, "w2")
	}()

	<-w1Stored
	close(startW2)
	<-w2Stored

	// Let W1's re-check fail and its rollback run while W2 is still in
	// flight: the stored link must stay W2's provisional value.
	close(allowW1)

	if err := <-w1Done; cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("W1 create = %v, want %s", err, driver.ReasonInvalidReference)
	}

	got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l")
	requireNoError(t, err, "get link after W1 rollback")

	if got.VirtualNetworkID != vnetC {
		t.Errorf("link after W1 rollback = %q, want W2's provisional %q untouched", got.VirtualNetworkID, vnetC)
	}

	// B exists again by the time W2's rollback decides what to restore:
	// handing W1's previous (absent) to W2 — not W1's provisional B — is
	// what keeps the final link absent.
	nets.add(vnetB)
	nets.remove(vnetC)
	close(allowW2)

	if err := <-w2Done; cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("W2 create = %v, want %s", err, driver.ReasonInvalidReference)
	}

	if got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l"); !cerrors.IsNotFound(err) {
		t.Errorf("link after both refusals = %+v, %v; want absent (the state before W1)", got, err)
	}
}

// TestOverlappingRefusedUpdatesRestoreOriginalLink proves the same chain
// over an existing link: W1 updates L→A to L→B, W2 updates it to L→C while
// W1 is in flight, W2 is refused first (restoring W1's provisional B), then
// W1 is refused — the original L→A must come back, not B.
func TestOverlappingRefusedUpdatesRestoreOriginalLink(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
		vnetC = "/vnets/c"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetA,
		Tags:             map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to A")

	nets := &mutableNetworks{present: map[string]bool{vnetA: true, vnetB: true, vnetC: true}}

	var w2Err error

	nets.onCall = func(id string, call int) {
		switch {
		case id == vnetB && call == 2:
			// W1's re-check: W2 lands its update and is refused (C gone)
			// first, restoring W1's provisional B; only then does W1's
			// re-check fail (B gone too).
			_, _, w2Err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
				VirtualNetworkID: vnetC,
				Tags:             map[string]string{"gen": "w2"},
			})
			nets.remove(vnetB)
		case id == vnetC && call == 2:
			nets.remove(vnetC)
		}
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
		Tags:             map[string]string{"gen": "w1"},
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("W1 update = %v, want %s", err, driver.ReasonInvalidReference)
	}

	if cerrors.ReasonOf(w2Err) != driver.ReasonInvalidReference {
		t.Fatalf("W2 update = %v, want %s", w2Err, driver.ReasonInvalidReference)
	}

	got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l")
	requireNoError(t, err, "get link after both refusals")

	if got.VirtualNetworkID != vnetA || got.Tags["orig"] != "yes" {
		t.Errorf("link after both refusals = %+v, want the original link to A restored", got)
	}
}

// TestRefusedUpdateRollbackAfterZoneDelete proves a rollback in flight when
// its zone is deleted (after a sweep removed the provisional link, so the
// zone looked empty) does not resurrect the link under the dead zone — nor
// under a later zone of the same name.
func TestRefusedUpdateRollbackAfterZoneDelete(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetA,
		Tags:             map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to A")

	nets := &mutableNetworks{present: map[string]bool{vnetA: true, vnetB: true}}

	var swept bool

	var zoneErr error

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		// W1's re-check: the vnet B delete sweeps the provisional link,
		// the (now link-less) zone is deleted, and only then does the
		// re-check answer false.
		swept = m.DeleteVirtualNetworkLinkMatching(ctx, rg, zone, "l", func(vnetID string) bool {
			return strings.EqualFold(vnetID, vnetB)
		})
		zoneErr = m.DeletePrivateZone(ctx, rg, zone)
		nets.remove(vnetB)
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
		Tags:             map[string]string{"orig": "no"},
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("update link = %v, want %s", err, driver.ReasonInvalidReference)
	}

	if !swept {
		t.Fatal("sweep did not remove the provisional link")
	}

	requireNoError(t, zoneErr, "delete emptied zone")

	if _, err := m.GetPrivateZone(ctx, rg, zone); !cerrors.IsNotFound(err) {
		t.Errorf("zone after delete and rollback err = %v, want NotFound", err)
	}

	_, _, err = m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "recreate zone")

	if got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l"); !cerrors.IsNotFound(err) {
		t.Errorf("link under recreated zone = %+v, %v; want NotFound (no resurrection)", got, err)
	}
}

// TestPendingUpdatePreviousBlocksCompetingLink proves a pending update's
// previous value still claims its network for conflicts: while L→A is
// provisionally replaced by L→B, creating M→A is refused with the link
// conflict, so the rollback restoring L→A cannot leave two links to A.
func TestPendingUpdatePreviousBlocksCompetingLink(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetA,
	})
	requireNoError(t, err, "create link to A")

	nets := &mutableNetworks{present: map[string]bool{vnetA: true, vnetB: true}}

	var competeErr error

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		// W1's re-check: a competing caller creates M→A while L's update
		// to B is still in flight, then B dies so W1 is refused.
		_, _, competeErr = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "m", driver.VirtualNetworkLink{
			VirtualNetworkID: vnetA,
		})
		nets.remove(vnetB)
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("update link = %v, want %s", err, driver.ReasonInvalidReference)
	}

	if cerrors.ReasonOf(competeErr) != driver.ReasonLinkConflict {
		t.Errorf("competing link = %v, want %s", competeErr, driver.ReasonLinkConflict)
	}

	if got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "m"); !cerrors.IsNotFound(err) {
		t.Errorf("competing link after refusals = %+v, %v; want NotFound", got, err)
	}

	got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l")
	requireNoError(t, err, "get original link")

	if got.VirtualNetworkID != vnetA {
		t.Errorf("original link = %q, want %q restored", got.VirtualNetworkID, vnetA)
	}
}

// purgeRecorder is an extension member recording the ids it is told to purge.
type purgeRecorder struct {
	mu  sync.Mutex
	ids []string
}

func (p *purgeRecorder) PurgeTree(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.ids = append(p.ids, id)

	return nil
}

func (*purgeRecorder) MoveTree(context.Context, scope.Move) error { return nil }

// TestSweptPendingUpdateKeepsLinkExtensions proves a sweep removing a
// provisional link write does not purge the link's extensions while the
// update is pending with a previous link to restore: after the refused
// update rolls back, the restored link keeps its extensions. A plain
// delete of the link still reports and purges them.
func TestSweptPendingUpdateKeepsLinkExtensions(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	reg := containers.NewRegistry(containers.Cascade)
	rec := &purgeRecorder{}

	reg.Register(rec)
	m.ReportTo(reg, "sub-1")

	const linkID = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/privateDnsZones/example.internal/virtualNetworkLinks/l"

	purgedLink := func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()

		for _, id := range rec.ids {
			if id == linkID {
				return true
			}
		}

		return false
	}

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetA,
		Tags:             map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to A")

	nets := &mutableNetworks{present: map[string]bool{vnetA: true, vnetB: true}}

	var swept bool

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		swept = m.DeleteVirtualNetworkLinkMatching(ctx, rg, zone, "l", func(vnetID string) bool {
			return strings.EqualFold(vnetID, vnetB)
		})
		nets.remove(vnetB)
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
		Tags:             map[string]string{"orig": "no"},
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("update link = %v, want %s", err, driver.ReasonInvalidReference)
	}

	if !swept {
		t.Fatal("sweep did not remove the provisional link")
	}

	got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l")
	requireNoError(t, err, "get restored link")

	if got.VirtualNetworkID != vnetA || got.Tags["orig"] != "yes" {
		t.Errorf("restored link = %+v, want the previous link to A intact", got)
	}

	if purgedLink() {
		t.Error("sweep of the provisional link purged the restored link's extensions")
	}

	requireNoError(t, m.DeleteVirtualNetworkLink(ctx, rg, zone, "l"), "delete link")

	if !purgedLink() {
		t.Error("plain link delete did not purge the link's extensions")
	}
}

// TestPendingChainPreviousValuesBlockCompetingLink proves every previous
// value in a pending chain claims its network for conflicts, not only the
// oldest: with L's updates O→A (W1) and A→B (W2) both in flight, creating
// M→A must be refused — W1 may still commit and W2's rollback then restores
// A, which would leave two links to A otherwise.
func TestPendingChainPreviousValuesBlockCompetingLink(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetO = "/vnets/o"
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetO,
		Tags:             map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to O")

	nets := &mutableNetworks{present: map[string]bool{vnetO: true, vnetA: true, vnetB: true}}

	var competeErr, w2Err error

	nets.onCall = func(id string, call int) {
		switch {
		case id == vnetA && call == 2:
			// W1's re-check (L: O→A in flight): W2 updates L→B, then A's
			// network dies so W1 is refused after W2 settles.
			_, _, w2Err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
				VirtualNetworkID: vnetB,
				Tags:             map[string]string{"gen": "w2"},
			})
			nets.remove(vnetA)
		case id == vnetB && call == 2:
			// W2's re-check: the chain is [W1 prev O, W2 prev A] — a
			// competing M→A runs now, then B dies so W2 is refused.
			_, _, competeErr = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "m", driver.VirtualNetworkLink{
				VirtualNetworkID: vnetA,
			})
			nets.remove(vnetB)
		}
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetA,
		Tags:             map[string]string{"gen": "w1"},
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("W1 update = %v, want %s", err, driver.ReasonInvalidReference)
	}

	if cerrors.ReasonOf(w2Err) != driver.ReasonInvalidReference {
		t.Fatalf("W2 update = %v, want %s", w2Err, driver.ReasonInvalidReference)
	}

	if cerrors.ReasonOf(competeErr) != driver.ReasonLinkConflict {
		t.Errorf("competing link = %v, want %s", competeErr, driver.ReasonLinkConflict)
	}

	if got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "m"); !cerrors.IsNotFound(err) {
		t.Errorf("competing link after refusals = %+v, %v; want NotFound", got, err)
	}

	got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l")
	requireNoError(t, err, "get link after both refusals")

	if got.VirtualNetworkID != vnetO || got.Tags["orig"] != "yes" {
		t.Errorf("link after both refusals = %+v, want the original link to O restored", got)
	}
}

// TestRefusedCreateAfterPartialUpdateRollsBack proves a partial update
// landing while a create is in flight does not cancel the create's pending
// write: when the create is then refused (its network deleted), the
// rollback still removes the link instead of leaving it pointing at the
// dead network.
func TestRefusedCreateAfterPartialUpdateRollsBack(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const vnetB = "/vnets/b"

	nets := &mutableNetworks{present: map[string]bool{vnetB: true}}

	var patchErr error

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		// The create's post-store re-check: a tags-only PATCH lands on the
		// provisional link, then the network dies so the re-check fails.
		_, patchErr = m.UpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLinkUpdate{
			Tags: map[string]string{"patched": "yes"},
		})
		nets.remove(vnetB)
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("create link = %v, want %s", err, driver.ReasonInvalidReference)
	}

	requireNoError(t, patchErr, "partial update during create")

	if got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l"); !cerrors.IsNotFound(err) {
		t.Errorf("link after refused create = %+v, %v; want NotFound (rolled back)", got, err)
	}
}

// TestPartialUpdateDuringCreateKeepsTagsOnSuccess proves the successful
// counterpart: a tags-only PATCH landing while a create is in flight
// survives the create's commit — the link exists with the patched tags.
func TestPartialUpdateDuringCreateKeepsTagsOnSuccess(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const vnetB = "/vnets/b"

	nets := &mutableNetworks{present: map[string]bool{vnetB: true}}

	var patchErr error

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		_, patchErr = m.UpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLinkUpdate{
			Tags: map[string]string{"patched": "yes"},
		})
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
	})
	requireNoError(t, err, "create link")
	requireNoError(t, patchErr, "partial update during create")

	got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l")
	requireNoError(t, err, "get link after create")

	if got.VirtualNetworkID != vnetB || got.Tags["patched"] != "yes" {
		t.Errorf("link after create = %+v, want link to B with the patched tags", got)
	}
}

// wirePurgeRecorder registers a purge recorder on m and returns the
// recorder plus a counter for one link ARM id.
func wirePurgeRecorder(m *privatedns.Mock) (*purgeRecorder, func() int) {
	reg := containers.NewRegistry(containers.Cascade)
	rec := &purgeRecorder{}

	reg.Register(rec)
	m.ReportTo(reg, "sub-1")

	const linkID = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/privateDnsZones/example.internal/virtualNetworkLinks/l"

	return rec, func() int {
		rec.mu.Lock()
		defer rec.mu.Unlock()

		count := 0

		for _, id := range rec.ids {
			if id == linkID {
				count++
			}
		}

		return count
	}
}

// TestSweptPendingUpdateCommitPurgesExtensions proves the deferred purge
// lands exactly once when a swept provisional update then commits: the
// sweep suppressed the delete report while the update was pending, the
// re-check passed (network alive), and the commit leaves the link absent —
// its extensions must be purged at that point, not never.
func TestSweptPendingUpdateCommitPurgesExtensions(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, linkPurges := wirePurgeRecorder(m)

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetA,
		Tags:             map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to A")

	nets := &mutableNetworks{present: map[string]bool{vnetA: true, vnetB: true}}

	var swept bool

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		// The update's re-check: a sweep removes the provisional link
		// (even though B is alive), so the commit that follows leaves
		// the link absent.
		swept = m.DeleteVirtualNetworkLinkMatching(ctx, rg, zone, "l", func(vnetID string) bool {
			return strings.EqualFold(vnetID, vnetB)
		})
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
		Tags:             map[string]string{"orig": "no"},
	})
	requireNoError(t, err, "update link")

	if !swept {
		t.Fatal("sweep did not remove the provisional link")
	}

	if got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l"); !cerrors.IsNotFound(err) {
		t.Errorf("link after swept commit = %+v, %v; want NotFound", got, err)
	}

	if n := linkPurges(); n != 1 {
		t.Errorf("link extension purges = %d, want exactly 1 (deferred to the commit)", n)
	}
}

// TestSweptPendingCreateCommitPurgesExtensionsOnce proves a non-provisional
// sweep (a create with no previous link) still purges immediately and the
// following commit does not purge a second time.
func TestSweptPendingCreateCommitPurgesExtensionsOnce(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, linkPurges := wirePurgeRecorder(m)

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const vnetB = "/vnets/b"

	nets := &mutableNetworks{present: map[string]bool{vnetB: true}}

	var swept bool

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		swept = m.DeleteVirtualNetworkLinkMatching(ctx, rg, zone, "l", func(vnetID string) bool {
			return strings.EqualFold(vnetID, vnetB)
		})
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
	})
	requireNoError(t, err, "create link")

	if !swept {
		t.Fatal("sweep did not remove the provisional link")
	}

	if got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l"); !cerrors.IsNotFound(err) {
		t.Errorf("link after swept create = %+v, %v; want NotFound", got, err)
	}

	if n := linkPurges(); n != 1 {
		t.Errorf("link extension purges = %d, want exactly 1 (immediate, no double at commit)", n)
	}
}

// overlappingRefusalRun drives two overlapping updates of L in flight
// together — W1: O→A, then W2: A→B — kills A and B (and O when killO),
// refuses W2 first, then W1. It returns both call errors, the link purge
// count observed between the two refusals, the mock and its purge counter.
func overlappingRefusalRun(t *testing.T, killO bool) (w1Err, w2Err error, midPurges int, m *privatedns.Mock, linkPurges func() int) {
	t.Helper()

	ctx := context.Background()
	m = newMock()

	_, linkPurges = wirePurgeRecorder(m)

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetO = "/vnets/o"
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetO,
		Tags:             map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to O")

	nets := &mutableNetworks{present: map[string]bool{vnetO: true, vnetA: true, vnetB: true}}

	w1Recheck := make(chan struct{})
	allowW1 := make(chan struct{})
	startW2 := make(chan struct{})
	w2Recheck := make(chan struct{})
	allowW2 := make(chan struct{})

	nets.onCall = func(id string, call int) {
		switch {
		case id == vnetA && call == 2:
			close(w1Recheck)
			<-allowW1
		case id == vnetB && call == 2:
			close(w2Recheck)
			<-allowW2
		}
	}
	m.SetNetworks(nets)

	put := func(vnetID, gen string) error {
		_, _, err := m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
			VirtualNetworkID: vnetID,
			Tags:             map[string]string{"gen": gen},
		})

		return err
	}

	w1Done := make(chan error, 1)
	w2Done := make(chan error, 1)

	go func() { w1Done <- put(vnetA, "w1") }()

	go func() {
		<-startW2
		w2Done <- put(vnetB, "w2")
	}()

	<-w1Recheck
	close(startW2)
	<-w2Recheck

	nets.remove(vnetA)
	nets.remove(vnetB)

	if killO {
		nets.remove(vnetO)
	}

	close(allowW2)
	w2Err = <-w2Done
	midPurges = linkPurges()

	close(allowW1)
	w1Err = <-w1Done

	return w1Err, w2Err, midPurges, m, linkPurges
}

// TestOverlappingRefusalsDeferPurgeUntilChainResolves proves the cleanup
// of a restored dead link does not purge the link's extensions while an
// earlier pending write may still restore its (live) previous link: W2's
// rollback restores dead A and removes it, but the purge waits; W1's
// rollback then restores live O and the extensions were never touched.
func TestOverlappingRefusalsDeferPurgeUntilChainResolves(t *testing.T) {
	w1Err, w2Err, midPurges, m, linkPurges := overlappingRefusalRun(t, false)

	if cerrors.ReasonOf(w2Err) != driver.ReasonInvalidReference {
		t.Fatalf("W2 update = %v, want %s", w2Err, driver.ReasonInvalidReference)
	}

	if cerrors.ReasonOf(w1Err) != driver.ReasonInvalidReference {
		t.Fatalf("W1 update = %v, want %s", w1Err, driver.ReasonInvalidReference)
	}

	if midPurges != 0 {
		t.Errorf("link purges after W2 refusal = %d, want 0 (deferred while W1 pending)", midPurges)
	}

	got, err := m.GetVirtualNetworkLink(context.Background(), rg, zone, "l")
	requireNoError(t, err, "get link after both refusals")

	if got.VirtualNetworkID != "/vnets/o" || got.Tags["orig"] != "yes" {
		t.Errorf("link after both refusals = %+v, want the original link to O restored", got)
	}

	if n := linkPurges(); n != 0 {
		t.Errorf("link extension purges = %d, want 0 (restored link keeps its extensions)", n)
	}
}

// TestOverlappingRefusalsFinalAbsencePurgesOnce proves the deferred purge
// lands exactly once when the chain finally resolves with no link: W2's
// dead restored link defers, W1's restored link is dead too and is cleaned
// up — one purge total, not two, and not zero.
func TestOverlappingRefusalsFinalAbsencePurgesOnce(t *testing.T) {
	w1Err, w2Err, midPurges, m, linkPurges := overlappingRefusalRun(t, true)

	if cerrors.ReasonOf(w2Err) != driver.ReasonInvalidReference {
		t.Fatalf("W2 update = %v, want %s", w2Err, driver.ReasonInvalidReference)
	}

	if cerrors.ReasonOf(w1Err) != driver.ReasonInvalidReference {
		t.Fatalf("W1 update = %v, want %s", w1Err, driver.ReasonInvalidReference)
	}

	if midPurges != 0 {
		t.Errorf("link purges after W2 refusal = %d, want 0 (deferred while W1 pending)", midPurges)
	}

	if got, err := m.GetVirtualNetworkLink(context.Background(), rg, zone, "l"); !cerrors.IsNotFound(err) {
		t.Errorf("link after both refusals = %+v, %v; want NotFound", got, err)
	}

	if n := linkPurges(); n != 1 {
		t.Errorf("link extension purges = %d, want exactly 1 (deferred purge landed at the end)", n)
	}
}

// TestCallerDeleteAfterSweptPendingUpdatePurgesOnce proves a caller delete
// of an already-swept provisional link still lands the deferred purge
// exactly once: the delete itself reports NotFound (the link is gone and
// the pending rollback is canceled, so the previous link is not restored),
// but the sweep's deferred extensions report is not lost with it.
func TestCallerDeleteAfterSweptPendingUpdatePurgesOnce(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	_, linkPurges := wirePurgeRecorder(m)

	_, _, err := m.CreateOrUpdatePrivateZone(ctx, rg, zone, driver.PrivateZone{})
	requireNoError(t, err, "create zone")

	const (
		vnetA = "/vnets/a"
		vnetB = "/vnets/b"
	)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetA,
		Tags:             map[string]string{"orig": "yes"},
	})
	requireNoError(t, err, "create link to A")

	nets := &mutableNetworks{present: map[string]bool{vnetA: true, vnetB: true}}

	var swept bool

	var deleteErr error

	purgesAfterDelete := -1

	nets.onCall = func(id string, call int) {
		if id != vnetB || call != 2 {
			return
		}

		// The update's re-check: a sweep removes the provisional link and
		// defers its purge, then a caller deletes the (already absent)
		// link, then B dies so the re-check fails.
		swept = m.DeleteVirtualNetworkLinkMatching(ctx, rg, zone, "l", func(vnetID string) bool {
			return strings.EqualFold(vnetID, vnetB)
		})
		deleteErr = m.DeleteVirtualNetworkLink(ctx, rg, zone, "l")
		purgesAfterDelete = linkPurges()
		nets.remove(vnetB)
	}
	m.SetNetworks(nets)

	_, _, err = m.CreateOrUpdateVirtualNetworkLink(ctx, rg, zone, "l", driver.VirtualNetworkLink{
		VirtualNetworkID: vnetB,
		Tags:             map[string]string{"orig": "no"},
	})
	if cerrors.ReasonOf(err) != driver.ReasonInvalidReference {
		t.Fatalf("update link = %v, want %s", err, driver.ReasonInvalidReference)
	}

	if !swept {
		t.Fatal("sweep did not remove the provisional link")
	}

	if !cerrors.IsNotFound(deleteErr) {
		t.Errorf("caller delete = %v, want NotFound", deleteErr)
	}

	if purgesAfterDelete != 1 {
		t.Errorf("link purges after caller delete = %d, want exactly 1 (deferred purge landed)", purgesAfterDelete)
	}

	if got, err := m.GetVirtualNetworkLink(ctx, rg, zone, "l"); !cerrors.IsNotFound(err) {
		t.Errorf("link after refused update = %+v, %v; want NotFound (caller delete canceled the rollback)", got, err)
	}

	if n := linkPurges(); n != 1 {
		t.Errorf("final link extension purges = %d, want exactly 1", n)
	}
}
