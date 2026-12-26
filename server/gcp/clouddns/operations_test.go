package clouddns_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	dns "google.golang.org/api/dns/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestCreationTimeFollowsClock: a managed zone's creationTime is the provider
// clock's time at create, on the create response and on later reads.
func TestCreationTimeFollowsClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2020, 10, 11, 12, 13, 14, 0, time.UTC))
	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject), config.WithClock(fc))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudDNS: cloud.CloudDNS, Clock: fc}))
	t.Cleanup(ts.Close)

	ctx := context.Background()

	svc, err := dns.NewService(ctx, sdkconfig.GCP(ts.URL, ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	created, err := svc.ManagedZones.Create(testProject, &dns.ManagedZone{
		Name: "clock-zone", DnsName: "clock.example.com.", Description: "d", Visibility: "public",
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("ManagedZones.Create: %v", err)
	}

	const want = "2020-10-11T12:13:14Z"
	if created.CreationTime != want {
		t.Fatalf("create creationTime = %q, want %q", created.CreationTime, want)
	}

	fc.Advance(time.Hour)

	got, err := svc.ManagedZones.Get(testProject, "clock-zone").Context(ctx).Do()
	if err != nil {
		t.Fatalf("ManagedZones.Get: %v", err)
	}

	if got.CreationTime != want {
		t.Fatalf("get creationTime = %q, want %q", got.CreationTime, want)
	}
}
