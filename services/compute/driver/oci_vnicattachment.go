package driver

import "context"

// OCIVNICAttachments connect an instance to a subnet.
type OCIVNICAttachments interface {
	ListVNICAttachments(ctx context.Context, compartmentID, instanceID, vnicID string) ([]OCIVNICAttachment, error)
	GetVNICAttachment(ctx context.Context, id string) (*OCIVNICAttachment, error)
	AttachVNIC(
		ctx context.Context, instanceID, subnetID, displayName, hostname string, nsgIDs []string,
	) (*OCIVNICAttachment, error)
	DetachVNIC(ctx context.Context, attachmentID string) error
}
