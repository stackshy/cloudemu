package driver

import "context"

// SubnetIPs is implemented by networking providers that own in-subnet address leases.
type SubnetIPs interface {
	// ReserveSubnetIP leases want (or, when empty, the first free host address) in subnet to holder.
	// A RESERVED internal address holding want gains holder in its users and becomes IN_USE. One of purpose
	// SHARED_LOADBALANCER_VIP takes several forwarding rules, any other address one user.
	ReserveSubnetIP(ctx context.Context, subnet, want, holder string) (string, error)
	// ReleaseSubnetIP drops holder's lease; a RESERVED address it used returns to RESERVED with no users.
	ReleaseSubnetIP(ctx context.Context, subnet, ip, holder string)
}
