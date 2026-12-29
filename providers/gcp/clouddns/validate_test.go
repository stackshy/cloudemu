package clouddns

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestRefusals(t *testing.T) {
	m := newTestMock()
	zoneID := changeZone(t, m)
	www := rrset("www.ex.com.", "A", "192.0.2.1")

	change := func(changes ...driver.RecordChange) func() error {
		return func() error { return m.ApplyRecordChanges(t.Context(), zoneID, changes) }
	}
	zone := func(cfg driver.ZoneConfig) func() error {
		cfg.Name = "other"

		return func() error {
			_, err := m.CreateZone(t.Context(), cfg)

			return err
		}
	}
	forward := func(ip, path string) *driver.ForwardingConfig {
		return &driver.ForwardingConfig{TargetNameServers: []driver.ForwardingTarget{{IPv4Address: ip, ForwardingPath: path}}}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{
			Name: "deletion twice", Call: change(del(www), del(www)),
			Message: "the change's deletions list the resource record set www.ex.com. (A) more than once",
		},
		{
			Name: "addition twice", Call: change(add(www), add(www)),
			Message: "the change's additions list the resource record set www.ex.com. (A) more than once",
		},
		{
			Name: "apex deletion", Call: change(del(rrset("ex.com.", "NS", "ns."))),
			Message: "the resource record set at the zone apex (NS) cannot be deleted",
		},
		{
			Name: "no data", Call: change(add(driver.RecordConfig{Name: "a.ex.com.", Type: "A"})),
			Message: "an addition must have a name, type, a non-negative ttl, and at least one rrdata",
		},
		{
			Name: "outside the zone", Call: change(add(rrset("a.evilex.com.", "A", "192.0.2.1"))),
			Message: "the resource record set name a.evilex.com. is not within the managed zone's DNS name ex.com.",
		},
		{
			Name: "public forwarding", Call: zone(driver.ZoneConfig{ForwardingConfig: forward("192.0.2.1", "")}),
			Message: "forwardingConfig and peeringConfig are only supported on private zones",
		},
		{
			Name: "forwarding and peering", Message: "forwardingConfig and peeringConfig cannot both be set on a zone",
			Call: zone(driver.ZoneConfig{
				Private: true, ForwardingConfig: forward("192.0.2.1", ""), PeeringConfig: &driver.PeeringConfig{TargetNetworkURL: "n"},
			}),
		},
		{
			Name: "forwarding target", Call: zone(driver.ZoneConfig{Private: true, ForwardingConfig: forward("bad", "")}),
			Message: `invalid forwarding target ipv4Address "bad"`,
		},
		{
			Name: "forwarding path", Call: zone(driver.ZoneConfig{Private: true, ForwardingConfig: forward("192.0.2.1", "bad")}),
			Message: "forwardingPath must be one of default, private",
		},
		{
			Name: "peering network", Call: zone(driver.ZoneConfig{Private: true, PeeringConfig: &driver.PeeringConfig{}}),
			Message: "peeringConfig.targetNetwork.networkUrl is required",
		},
		{
			Name: "forwarding added to a public zone", Message: "forwardingConfig and peeringConfig are only supported on private zones",
			Call: func() error {
				_, err := m.UpdateZone(t.Context(), driver.ZoneConfig{Name: "z", ForwardingConfig: forward("192.0.2.1", "")})

				return err
			},
		},
	})
}

func TestZoneRulesAndLookups(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	for _, tc := range []struct{ name, dnsName, visibility string }{
		{"", "a.example.", ""}, {"Bad", "a.example.", ""}, {"bad-", "a.example.", ""}, {strings.Repeat("a", 64), "a.example.", ""},
		{"z", "", ""}, {"z", "a.example", ""}, {"z", "a.example.", "hidden"},
	} {
		if err := m.CheckNewZone(ctx, tc.name, tc.dnsName, tc.visibility); !cerrors.IsInvalidArgument(err) {
			t.Errorf("CheckNewZone(%+v) = %v, want InvalidArgument", tc, err)
		}
	}

	if err := m.CheckNewZone(ctx, "a-1", "a.example.", "private"); err != nil {
		t.Errorf("valid zone: %v", err)
	}

	zone, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "z", DNSName: "a.example.", Scope: scope.Scope{Project: "p"}})
	if err != nil {
		t.Fatal(err)
	}

	for _, ref := range []string{"z", numericID(zone.ID)} {
		if id, err := m.FindZoneID(ctx, "p", ref); err != nil || id != zone.ID {
			t.Errorf("FindZoneID(%s) = %q, %v", ref, id, err)
		}
	}

	_, missingZone := m.FindZoneID(ctx, "p", "none")
	_, missingChange := m.GetZoneChange(ctx, zone.ID, "9")
	_, missingKey := m.GetDNSKey(ctx, zone.ID, "9", nil)

	for _, err := range []error{missingZone, missingChange, missingKey} {
		if !cerrors.IsNotFound(err) {
			t.Errorf("err = %v, want NotFound", err)
		}
	}
}
