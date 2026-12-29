package driver

import "context"

// VPCZoneLister is an OPTIONAL capability, discovered by type assertion:
// Route 53 lists the private zones associated with a VPC. Both the id and the
// region of the VPC are required.
type VPCZoneLister interface {
	ListZonesByVPC(ctx context.Context, vpc VPCAssociation) ([]ZoneInfo, error)
}
