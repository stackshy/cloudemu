package route53

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

func TestChangeRules(t *testing.T) {
	m := newTestMock()
	zoneID := createTestZone(m).ID
	weight := 1

	try := func(ch driver.RecordChange) func() error {
		return func() error { return m.ApplyRecordChanges(context.Background(), zoneID, []driver.RecordChange{ch}) }
	}
	create := func(cfg driver.RecordConfig) func() error { return try(change(driver.RecordCreate, cfg)) }

	const (
		oneOf    = "Invalid request: Expected exactly one of [AliasTarget, all of [TTL, and ResourceRecords], or TrafficPolicyInstanceId], but found "
		typeEnum = "1 validation error detected: Value 'X' at 'resourceRecordSet.type' failed to satisfy constraint: " +
			"Member must satisfy enum value set: [SOA, A, TXT, NS, CNAME, MX, NAPTR, PTR, SRV, SPF, AAAA, CAA, DS, TLSA, SSHFP, SVCB, HTTPS]"
	)

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "no name", Message: "record set name and type are required", Call: create(driver.RecordConfig{Type: "A"})},
		{Name: "type", Message: typeEnum, Call: create(driver.RecordConfig{Name: "a.example.com.", Type: "X"})},
		{Name: "no TTL", Message: oneOf + "none in Change with [Name=a.example.com., Type=A]",
			Call: create(driver.RecordConfig{Name: "a.example.com.", Type: "A", Values: []string{"192.0.2.1"}})},
		{Name: "alias with TTL", Message: oneOf + "more than one in Change with [Name=a.example.com., Type=A]",
			Call: try(driver.RecordChange{Action: driver.RecordCreate, TTLSet: true, Record: driver.RecordConfig{
				Name: "a.example.com.", Type: "A", AliasTarget: &driver.AliasTarget{DNSName: "b.example.com."},
			}})},
		{Name: "action", Message: `unsupported change action "MOVE"`, Call: try(change("MOVE", aRecord("a.example.com.", "192.0.2.1")))},
	})

	for _, row := range []drivertest.Refusal{
		{Name: "apex CNAME", Message: "RRSet of type CNAME with DNS name example.com. is not permitted at apex in zone example.com.",
			Call: create(driver.RecordConfig{Name: "example.com.", Type: "CNAME", TTL: 60, Values: []string{"b.example.net."}})},
		{Name: "two CNAME values", Message: "RRSet of type CNAME with DNS name a.example.com. must have exactly one value",
			Call: create(driver.RecordConfig{Name: "a.example.com.", Type: "CNAME", TTL: 60, Values: []string{"b.example.net.", "c.example.net."}})},
		{Name: "weight", Message: `record set "a.example.com." A: SetIdentifier is required for weighted routing`,
			Call: create(driver.RecordConfig{Name: "a.example.com.", Type: "A", TTL: 60, Values: []string{"192.0.2.1"}, Weight: &weight})},
		{Name: "IPv4", Message: "[Invalid Resource Record: 'FATAL problem: ARRDATAIllegalIPv4Address " +
			"(Value is not a valid IPv4 address) encountered with 'x'']", Call: create(aRecord("a.example.com.", "x"))},
		{Name: "IPv6", Message: "[Invalid Resource Record: 'FATAL problem: AAAARRDATAIllegalIPv6Address " +
			"(Value is not a valid IPv6 address) encountered with 'x'']",
			Call: create(driver.RecordConfig{Name: "a.example.com.", Type: "AAAA", TTL: 60, Values: []string{"x"}})},
	} {
		if err := row.Call(); !errors.IsFailedPrecondition(err) || errors.Message(err) != row.Message {
			t.Errorf("%s: err = %v, want %q", row.Name, err, row.Message)
		}
	}
}

func TestVPCAssociationRules(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	vpc := driver.VPCAssociation{VPCID: "vpc-1", VPCRegion: "us-east-1"}

	private, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "internal.com", Private: true, VPCs: []driver.VPCAssociation{vpc}})
	requireNoError(t, err)

	public := createTestZone(m)

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "public zone", Reason: "PublicZoneVPCAssociation", Message: "You're trying to associate a VPC with a public hosted zone. " +
			"Amazon Route 53 doesn't support associating a VPC with a public hosted zone.",
			Call: func() error { return m.AssociateVPC(ctx, public.ID, vpc) }},
		{Name: "last", Reason: "LastVPCAssociation", Message: "The VPC that you're trying to disassociate from the private hosted zone is " +
			"the last VPC that is associated with the hosted zone. Amazon Route 53 doesn't support disassociating the last VPC from a hosted zone.",
			Call: func() error { return m.DisassociateVPC(ctx, private.ID, vpc) }},
	})

	err = m.DisassociateVPC(ctx, private.ID, driver.VPCAssociation{VPCID: "vpc-2", VPCRegion: "us-east-1"})
	if !errors.IsNotFound(err) || errors.ReasonOf(err) != "VPCAssociationNotFound" {
		t.Errorf("not associated: err = %v", err)
	}
}
