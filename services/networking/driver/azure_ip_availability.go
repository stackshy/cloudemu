package driver

import "context"

// AzureIPAvailability is the answer to an address check: whether the address
// is free, and other free addresses of its subnet when it is not.
type AzureIPAvailability struct {
	Available   bool
	Suggestions []string
}

// AzureIPAvailabilities is an OPTIONAL, type-asserted capability next to
// Networking, implemented by the Azure provider only.
type AzureIPAvailabilities interface {
	// CheckAzureIPAddress reports whether an IPv4 address is free in the virtual
	// network with the name, or NotFound. An address outside every subnet is free.
	CheckAzureIPAddress(ctx context.Context, vnetName, ipAddress string) (AzureIPAvailability, error)
}
