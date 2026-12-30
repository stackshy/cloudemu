package driver

import "context"

// OCIVNICs are network interfaces and the private IPs on them.
type OCIVNICs interface {
	UpdateVNIC(ctx context.Context, id string, name, hostname *string, nsgIDs []string) (*OCIVNIC, error)
	VNICsInNSG(ctx context.Context, nsgID string) ([]OCIVNIC, error)
	CreatePrivateIP(ctx context.Context, vnicID, address, name, hostname string) (*OCIPrivateIP, error)
	DeletePrivateIP(ctx context.Context, id string) error
	UpdatePrivateIP(ctx context.Context, id string, name, hostname *string) (*OCIPrivateIP, error)
}
