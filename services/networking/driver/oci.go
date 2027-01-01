package driver

// OCIStateAvailable is the lifecycle state of a networking resource in use.
const OCIStateAvailable = "AVAILABLE"

// Public IP lifetimes. OCI's reserved IPs outlive the resource they are
// assigned to; ephemeral ones do not.
const (
	OCILifetimeReserved  = "RESERVED"
	OCILifetimeEphemeral = "EPHEMERAL"
)

// OCIEndpointTypeGateway is the endpoint kind an OCI service gateway maps to:
// traffic is routed to the Oracle Services Network, never through an ENI.
const OCIEndpointTypeGateway = "Gateway"

// OCIDefaultResources names the resources OCI creates alongside a VCN and
// reports on the VCN itself. The portable VPC projection has no room for them.
type OCIDefaultResources struct {
	RouteTableID   string
	SecurityListID string
	DHCPOptionsID  string
}

// OCIDHCPOptions is OCI's DHCP options set, attached to a VCN and referenced by
// its subnets. The portable networking driver has no equivalent, so this is
// an OCI-only capability discovered by type assertion.
type OCIDHCPOptions struct {
	ID              string
	VCNID           string
	Name            string
	ServerType      string
	CustomDNSServer []string
	SearchDomains   []string
	IsDefault       bool
	State           string
}

// OCILocalPeeringGateway is one end of a VCN-to-VCN peering. The portable driver
// models the connection between two VCNs but neither gateway either side of
// it, so the handler reads this.
type OCILocalPeeringGateway struct {
	ID                  string
	VCNID               string
	PeerID              string
	PeeringStatus       string
	PeerAdvertisedCIDRs []string
	Tags                map[string]string
}

// OCIVNIC is OCI's view of a network interface. The portable projection carries
// no address, MAC or security group membership, so the handler reads this.
type OCIVNIC struct {
	ID         string
	VCNID      string
	SubnetID   string
	Name       string
	Hostname   string
	MacAddress string
	IsPrimary  bool
	NSGIDs     []string
	PrivateIP  string
	PublicIP   string
	State      string
}

// OCIPrivateIP is OCI's private IP resource, an address on a VNIC.
type OCIPrivateIP struct {
	ID        string
	SubnetID  string
	VNICID    string
	Address   string
	Name      string
	Hostname  string
	IsPrimary bool
}
