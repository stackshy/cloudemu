package route53

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

// TestCreateZoneWithVPCs proves create-time VPC associations are stored and
// returned on GetZone, detached from the caller's slice.
func TestCreateZoneWithVPCs(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	vpcs := []driver.VPCAssociation{{VPCID: "vpc-1", VPCRegion: "us-east-1"}}

	info, err := m.CreateZone(ctx, driver.ZoneConfig{Name: "internal.com", Private: true, VPCs: vpcs})
	requireNoError(t, err)
	assertEqual(t, 1, len(info.VPCs))

	// Mutating the caller's slice must not reach the store.
	vpcs[0].VPCID = "mutated"

	got, err := m.GetZone(ctx, info.ID)
	requireNoError(t, err)
	assertEqual(t, 1, len(got.VPCs))
	assertEqual(t, "vpc-1", got.VPCs[0].VPCID)
}

// TestAssociateVPCIdempotent proves associating adds a VPC and is a no-op when
// the VPC is already associated.
func TestAssociateVPCIdempotent(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	info, err := m.CreateZone(ctx, driver.ZoneConfig{
		Name:    "internal.com",
		Private: true,
		VPCs:    []driver.VPCAssociation{{VPCID: "vpc-1", VPCRegion: "us-east-1"}},
	})
	requireNoError(t, err)

	requireNoError(t, m.AssociateVPC(ctx, info.ID, driver.VPCAssociation{VPCID: "vpc-2", VPCRegion: "us-east-1"}))

	got, err := m.GetZone(ctx, info.ID)
	requireNoError(t, err)
	assertEqual(t, 2, len(got.VPCs))

	// Re-associating vpc-2 is idempotent.
	requireNoError(t, m.AssociateVPC(ctx, info.ID, driver.VPCAssociation{VPCID: "vpc-2", VPCRegion: "us-east-1"}))

	got, err = m.GetZone(ctx, info.ID)
	requireNoError(t, err)
	assertEqual(t, 2, len(got.VPCs))
}

// TestDisassociateVPC proves disassociating removes exactly the requested VPC.
func TestDisassociateVPC(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	info, err := m.CreateZone(ctx, driver.ZoneConfig{
		Name:    "internal.com",
		Private: true,
		VPCs: []driver.VPCAssociation{
			{VPCID: "vpc-1", VPCRegion: "us-east-1"},
			{VPCID: "vpc-2", VPCRegion: "us-east-1"},
		},
	})
	requireNoError(t, err)

	requireNoError(t, m.DisassociateVPC(ctx, info.ID, driver.VPCAssociation{VPCID: "vpc-1", VPCRegion: "us-east-1"}))

	got, err := m.GetZone(ctx, info.ID)
	requireNoError(t, err)
	assertEqual(t, 1, len(got.VPCs))
	assertEqual(t, "vpc-2", got.VPCs[0].VPCID)
}

// TestAssociateVPCMissingZone proves a missing zone is a NotFound.
func TestAssociateVPCMissingZone(t *testing.T) {
	m := newTestMock()

	err := m.AssociateVPC(context.Background(), "ZNONE", driver.VPCAssociation{VPCID: "vpc-1", VPCRegion: "us-east-1"})
	assertError(t, err, true)
}

func TestListZonesByVPC(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	one, two := driver.VPCAssociation{VPCID: "vpc-1", VPCRegion: "us-east-1"}, driver.VPCAssociation{VPCID: "vpc-2", VPCRegion: "us-east-1"}

	for name, vpcs := range map[string][]driver.VPCAssociation{"a.com": {one}, "b.com": {two}, "c.com": {one, two}} {
		_, err := m.CreateZone(ctx, driver.ZoneConfig{Name: name, Private: true, VPCs: vpcs})
		requireNoError(t, err)
	}

	zones, err := m.ListZonesByVPC(ctx, one)
	requireNoError(t, err)
	assertEqual(t, 2, len(zones))

	for _, vpc := range []driver.VPCAssociation{{VPCID: "vpc-1"}, {VPCRegion: "us-east-1"}} {
		if _, err := m.ListZonesByVPC(ctx, vpc); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%+v: err = %v, want InvalidArgument", vpc, err)
		}
	}
}
