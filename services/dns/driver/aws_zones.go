package driver

import "context"

// VPCZoneLister is an OPTIONAL capability, discovered by type assertion:
// Route 53 lists the private zones associated with a VPC. Both the id and the
// region of the VPC are required.
type VPCZoneLister interface {
	ListZonesByVPC(ctx context.Context, vpc VPCAssociation) ([]ZoneInfo, error)
}

// ChangeTracker is an OPTIONAL capability, discovered by type assertion: AWS
// Route 53 gives every change an id and reports its status.
type ChangeTracker interface {
	NewChange(ctx context.Context) ChangeInfo
	GetChange(ctx context.Context, id string) ChangeInfo
}

// ZoneCommentUpdater is an OPTIONAL capability, discovered by type assertion:
// it changes the comment of an AWS Route 53 hosted zone.
type ZoneCommentUpdater interface {
	UpdateZoneComment(ctx context.Context, id, comment string) (*ZoneInfo, error)
}

// Route53Tagger is an OPTIONAL capability, discovered by type assertion: the
// tags of an AWS Route 53 hosted zone or health check.
type Route53Tagger interface {
	ChangeResourceTags(ctx context.Context, resourceID string, add map[string]string, remove []string) error
	ListResourceTags(ctx context.Context, resourceID string) (map[string]string, error)
}

// VPCAssociator is an OPTIONAL capability, discovered by type assertion: it
// connects VPCs with a private AWS Route 53 hosted zone.
type VPCAssociator interface {
	AssociateVPC(ctx context.Context, zoneID string, vpc VPCAssociation) error
	DisassociateVPC(ctx context.Context, zoneID string, vpc VPCAssociation) error
}
