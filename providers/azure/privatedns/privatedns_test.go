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
	present map[string]bool
	calls   map[string]int
	onCall  func(id string, call int)
}

func (n *mutableNetworks) HasVirtualNetwork(id string) bool {
	if n.calls == nil {
		n.calls = map[string]int{}
	}

	n.calls[id]++

	if n.onCall != nil {
		n.onCall(id, n.calls[id])
	}

	return n.present[id]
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
