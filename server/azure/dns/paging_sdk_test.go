package dns_test

import (
	"context"
	"fmt"
	"testing"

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
