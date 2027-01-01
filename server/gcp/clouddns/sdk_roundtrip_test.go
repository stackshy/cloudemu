package clouddns_test

import (
	"context"
	"errors"
	"math"
	"net/http/httptest"
	"strconv"
	"testing"

	dns "google.golang.org/api/dns/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const testProject = "demo"

func newDNSService(t *testing.T) *dns.Service {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	srv := gcpserver.New(gcpserver.Drivers{CloudDNS: cloud.CloudDNS})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := dns.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("dns.NewService: %v", err)
	}

	return svc
}

func TestSDKCloudDNSZoneLifecycle(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	created, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{
		Name:        "example-zone",
		DnsName:     "example.com.",
		Description: "test zone",
		Visibility:  "public",
		Labels:      map[string]string{"env": "test"},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("ManagedZones.Create: %v", err)
	}

	if created.Name != "example-zone" {
		t.Fatalf("got zone name %q, want example-zone", created.Name)
	}

	if created.Id == 0 {
		t.Fatalf("Create returned zero zone id: %+v", created)
	}

	// Cloud DNS lets a zone be addressed by its numeric id as well as its name.
	byID, err := svc.ManagedZones.Get(testProject, strconv.FormatUint(created.Id, 10)).Context(ctx).Do()
	if err != nil {
		t.Fatalf("ManagedZones.Get(by numeric id): %v", err)
	}
	if byID.Name != "example-zone" {
		t.Fatalf("Get(by id) = %q, want example-zone", byID.Name)
	}

	got, err := svc.ManagedZones.Get(testProject, "example-zone").Context(ctx).Do()
	if err != nil {
		t.Fatalf("ManagedZones.Get: %v", err)
	}

	if got.Labels["env"] != "test" {
		t.Fatalf("labels = %v, want env=test", got.Labels)
	}

	if got.Visibility != "public" {
		t.Fatalf("visibility = %q, want public", got.Visibility)
	}

	list, err := svc.ManagedZones.List(testProject).Context(ctx).Do()
	if err != nil {
		t.Fatalf("ManagedZones.List: %v", err)
	}

	if len(list.ManagedZones) != 1 || list.ManagedZones[0].Name != "example-zone" {
		t.Fatalf("List = %+v, want one zone example-zone", list.ManagedZones)
	}

	if err := svc.ManagedZones.Delete(testProject, "example-zone").Context(ctx).Do(); err != nil {
		t.Fatalf("ManagedZones.Delete: %v", err)
	}

	_, err = svc.ManagedZones.Get(testProject, "example-zone").Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 404 {
		t.Fatalf("Get after delete: got %v, want 404", err)
	}
}

func TestSDKCloudDNSRecordChanges(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	if _, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{
		Name:    "records-zone",
		DnsName: "records.com.",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("ManagedZones.Create: %v", err)
	}

	rrset := &dns.ResourceRecordSet{
		Name:    "www.records.com.",
		Type:    "A",
		Ttl:     300,
		Rrdatas: []string{"192.0.2.1"},
	}

	change, err := svc.Changes.Create(testProject, "records-zone", &dns.Change{
		Additions: []*dns.ResourceRecordSet{rrset},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Changes.Create(add): %v", err)
	}

	if change.Status != "done" {
		t.Fatalf("change status = %q, want done", change.Status)
	}

	rrsets, err := svc.ResourceRecordSets.List(testProject, "records-zone").Context(ctx).Do()
	if err != nil {
		t.Fatalf("ResourceRecordSets.List: %v", err)
	}

	// The zone also carries the auto-created apex SOA + NS records, so filter to
	// the user-added record set before asserting.
	user := userRrsets(rrsets.Rrsets)
	if len(user) != 1 {
		t.Fatalf("got %d user rrsets, want 1: %+v", len(user), user)
	}

	got := user[0]
	if got.Name != "www.records.com." || got.Type != "A" || got.Ttl != 300 {
		t.Fatalf("rrset = %+v, want www.records.com. A 300", got)
	}

	if len(got.Rrdatas) != 1 || got.Rrdatas[0] != "192.0.2.1" {
		t.Fatalf("rrdatas = %v, want [192.0.2.1]", got.Rrdatas)
	}

	// Delete the record via a change with a deletion.
	if _, err := svc.Changes.Create(testProject, "records-zone", &dns.Change{
		Deletions: []*dns.ResourceRecordSet{rrset},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Changes.Create(delete): %v", err)
	}

	after, err := svc.ResourceRecordSets.List(testProject, "records-zone").Context(ctx).Do()
	if err != nil {
		t.Fatalf("ResourceRecordSets.List after delete: %v", err)
	}

	if got := userRrsets(after.Rrsets); len(got) != 0 {
		t.Fatalf("got %d user rrsets after delete, want 0: %+v", len(got), got)
	}
}

// userRrsets drops the apex SOA and NS record sets Cloud DNS auto-creates so a
// test can assert on just the record sets it added.
func userRrsets(in []*dns.ResourceRecordSet) []*dns.ResourceRecordSet {
	out := make([]*dns.ResourceRecordSet, 0, len(in))
	for _, r := range in {
		if r.Type == "SOA" || r.Type == "NS" {
			continue
		}
		out = append(out, r)
	}
	return out
}

// TestSDKCloudDNSUpdateRecord guards the #321 fix: the canonical record update
// (delete old rrset + add new one with the SAME name+type in one change) must
// succeed, not fail with AlreadyExists. It also asserts dnsName round-trips.
func TestSDKCloudDNSUpdateRecord(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	zone, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{
		Name:    "upd-zone",
		DnsName: "upd.example.com.",
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("ManagedZones.Create: %v", err)
	}

	if zone.DnsName != "upd.example.com." {
		t.Errorf("dnsName=%q want upd.example.com. (should not be the zone name)", zone.DnsName)
	}

	old := &dns.ResourceRecordSet{Name: "www.upd.example.com.", Type: "A", Ttl: 300, Rrdatas: []string{"192.0.2.1"}}

	if _, err := svc.Changes.Create(testProject, "upd-zone", &dns.Change{
		Additions: []*dns.ResourceRecordSet{old},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Changes.Create(add): %v", err)
	}

	// Update = delete old + add new, same name+type, one atomic change.
	updated := &dns.ResourceRecordSet{Name: "www.upd.example.com.", Type: "A", Ttl: 600, Rrdatas: []string{"192.0.2.2"}}

	change, err := svc.Changes.Create(testProject, "upd-zone", &dns.Change{
		Deletions: []*dns.ResourceRecordSet{old},
		Additions: []*dns.ResourceRecordSet{updated},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Changes.Create(delete+add same rrset) failed (the #321 bug): %v", err)
	}

	if change.Id == "" || change.Id == "1" {
		t.Errorf("change id=%q want a unique non-placeholder id", change.Id)
	}

	rrsets, err := svc.ResourceRecordSets.List(testProject, "upd-zone").Context(ctx).Do()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	user := userRrsets(rrsets.Rrsets)
	if len(user) != 1 || user[0].Ttl != 600 || user[0].Rrdatas[0] != "192.0.2.2" {
		t.Fatalf("after update rrsets=%+v want single 600/192.0.2.2", user)
	}
}

// TestSDKCloudDNSZoneIDFitsInt64 guards against the managed-zone id overflowing
// a signed int64. Real Cloud DNS ids fit in int64, and Terraform's google
// provider reads managed_zone_id as an int (its flatten runs
// strconv.ParseInt(id, 10, 64)); a fold that produced a full-range uint64
// broke the managed-zone read with "expected type 'int', got unconvertible
// type 'string'". The id must stay a non-zero value within [1, math.MaxInt64].
func TestSDKCloudDNSZoneIDFitsInt64(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	// Several distinct zones so a range of folded ids is exercised, not one.
	for _, name := range []string{"id-zone-a", "id-zone-b", "id-zone-c", "id-zone-d"} {
		zone, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{
			Name:    name,
			DnsName: name + ".example.com.",
		}).Context(ctx).Do()
		if err != nil {
			t.Fatalf("ManagedZones.Create(%s): %v", name, err)
		}

		if zone.Id == 0 {
			t.Fatalf("zone %s: id is 0, want a non-zero managed-zone id", name)
		}

		if zone.Id > math.MaxInt64 {
			t.Fatalf("zone %s: id %d exceeds math.MaxInt64 (%d) — Terraform reads it as int64 and would fail",
				name, zone.Id, int64(math.MaxInt64))
		}

		// Mirror the provider's parse to prove the wire string round-trips to int64.
		if _, perr := strconv.ParseInt(strconv.FormatUint(zone.Id, 10), 10, 64); perr != nil {
			t.Fatalf("zone %s: id %d does not parse as int64: %v", name, zone.Id, perr)
		}
	}
}

func TestSDKCloudDNSErrors(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	_, err := svc.ManagedZones.Get(testProject, "missing").Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 404 {
		t.Fatalf("Get(missing): got %v, want 404", err)
	}

	if _, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{
		Name:    "dup",
		DnsName: "dup.com.",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Applying a change against a missing zone is a 404.
	_, err = svc.Changes.Create(testProject, "missing", &dns.Change{
		Additions: []*dns.ResourceRecordSet{{Name: "a.missing.", Type: "A", Ttl: 60, Rrdatas: []string{"1.1.1.1"}}},
	}).Context(ctx).Do()
	if !errors.As(err, &gerr) || gerr.Code != 404 {
		t.Fatalf("Changes.Create(missing zone): got %v, want 404", err)
	}
}

// TestSDKCloudDNSDuplicateZoneName asserts a managed-zone name must be unique
// within a project: creating the same name twice fails the second time.
func TestSDKCloudDNSDuplicateZoneName(t *testing.T) {
	svc := newDNSService(t)
	ctx := context.Background()

	zone := &dns.ManagedZone{Name: "dup-zone", DnsName: "dup.example.com.", Visibility: "public"}
	if _, err := svc.ManagedZones.Create(testProject, zone).Context(ctx).Do(); err != nil {
		t.Fatalf("first Create: %v", err)
	}

	_, err := svc.ManagedZones.Create(testProject, zone).Context(ctx).Do()
	if err == nil {
		t.Fatal("second Create of the same managed-zone name returned nil error, want a conflict")
	}
}
