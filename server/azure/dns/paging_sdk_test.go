package dns_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
)

// Record set lists honor $top and continue through nextLink.
func TestSDKRecordSetListTop(t *testing.T) {
	zones, records := newDNSClients(t)
	ctx := context.Background()

	if _, err := zones.CreateOrUpdate(ctx, testRG, "page.com", armdns.Zone{Location: to.Ptr("global")}, nil); err != nil {
		t.Fatal(err)
	}

	for i := range 5 {
		if _, err := records.CreateOrUpdate(ctx, testRG, "page.com", fmt.Sprintf("h%d", i), armdns.RecordTypeA, armdns.RecordSet{
			Properties: &armdns.RecordSetProperties{TTL: to.Ptr(int64(60)), ARecords: []*armdns.ARecord{{IPv4Address: to.Ptr("192.0.2.1")}}},
		}, nil); err != nil {
			t.Fatal(err)
		}
	}

	pager := records.NewListByDNSZonePager(testRG, "page.com", &armdns.RecordSetsClientListByDNSZoneOptions{Top: to.Ptr[int32](2)})

	pages, total := 0, 0

	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}

		if len(page.Value) > 2 {
			t.Fatalf("page holds %d record sets, want at most 2", len(page.Value))
		}

		pages++
		total += len(page.Value)
	}

	// Five A records plus the zone's SOA and NS sets.
	if total != 7 || pages != 4 {
		t.Fatalf("listed %d record sets over %d pages, want 7 over 4", total, pages)
	}
}

// Every record set list honors $recordsetnamesuffix, before $top counts.
func TestSDKRecordSetListNameSuffix(t *testing.T) {
	zones, records := newDNSClients(t)
	ctx := context.Background()

	if _, err := zones.CreateOrUpdate(ctx, testRG, "suffix.com", armdns.Zone{Location: to.Ptr("global")}, nil); err != nil {
		t.Fatal(err)
	}

	put := func(name string, recordType armdns.RecordType, props armdns.RecordSetProperties) {
		t.Helper()

		props.TTL = to.Ptr(int64(60))
		if _, err := records.CreateOrUpdate(ctx, testRG, "suffix.com", name, recordType, armdns.RecordSet{Properties: &props}, nil); err != nil {
			t.Fatal(err)
		}
	}

	// "prod" and "webprod" end with the letters of the suffix, but not with ".prod".
	for _, name := range []string{"api.prod", "db.PROD", "api.test", "prod", "webprod", "www"} {
		put(name, armdns.RecordTypeA, armdns.RecordSetProperties{ARecords: []*armdns.ARecord{{IPv4Address: to.Ptr("192.0.2.1")}}})
	}

	put("txt.prod", armdns.RecordTypeTXT, armdns.RecordSetProperties{TxtRecords: []*armdns.TxtRecord{{Value: []*string{to.Ptr("v")}}}})

	byZone := func(suffix string, top *int32) ([]string, int) {
		return listedNames(t, records.NewListByDNSZonePager(testRG, "suffix.com",
			&armdns.RecordSetsClientListByDNSZoneOptions{Recordsetnamesuffix: &suffix, Top: top}),
			func(p armdns.RecordSetsClientListByDNSZoneResponse) []*armdns.RecordSet { return p.Value })
	}
	allByZone := func(suffix string, top *int32) ([]string, int) {
		return listedNames(t, records.NewListAllByDNSZonePager(testRG, "suffix.com",
			&armdns.RecordSetsClientListAllByDNSZoneOptions{RecordSetNameSuffix: &suffix, Top: top}),
			func(p armdns.RecordSetsClientListAllByDNSZoneResponse) []*armdns.RecordSet { return p.Value })
	}
	byType := func(suffix string, top *int32) ([]string, int) {
		return listedNames(t, records.NewListByTypePager(testRG, "suffix.com", armdns.RecordTypeA,
			&armdns.RecordSetsClientListByTypeOptions{Recordsetnamesuffix: &suffix, Top: top}),
			func(p armdns.RecordSetsClientListByTypeResponse) []*armdns.RecordSet { return p.Value })
	}

	for _, tc := range []struct {
		list   string
		names  func(suffix string, top *int32) ([]string, int)
		suffix string
		top    *int32
		want   []string
		pages  int
	}{
		{"by zone", byZone, "prod", nil, []string{"api.prod", "db.PROD", "txt.prod"}, 1},
		{"by zone, two a page", byZone, "prod", to.Ptr[int32](2), []string{"api.prod", "db.PROD", "txt.prod"}, 2},
		{"all by zone", allByZone, "PROD", nil, []string{"api.prod", "db.PROD", "txt.prod"}, 1},
		{"by type", byType, "prod", nil, []string{"api.prod", "db.PROD"}, 1},
		{"no match", byZone, "nothing", nil, nil, 1},
		{"empty suffix", byType, "", nil, []string{"api.prod", "api.test", "db.PROD", "prod", "webprod", "www"}, 1},
	} {
		t.Run(tc.list, func(t *testing.T) {
			names, pages := tc.names(tc.suffix, tc.top)
			if !slices.Equal(names, tc.want) || pages != tc.pages {
				t.Fatalf("listed %v over %d pages, want %v over %d", names, pages, tc.want, tc.pages)
			}
		})
	}
}

// listedNames reads a pager to its end and returns the sorted names of the
// record sets, and how many pages held them.
func listedNames[T any](t *testing.T, pager *runtime.Pager[T], value func(T) []*armdns.RecordSet) (names []string, pages int) {
	t.Helper()

	for pager.More() {
		page, err := pager.NextPage(context.Background())
		if err != nil {
			t.Fatal(err)
		}

		pages++

		for _, rs := range value(page) {
			names = append(names, *rs.Name)
		}
	}

	slices.Sort(names)

	return names, pages
}
