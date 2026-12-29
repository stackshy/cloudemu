package driver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// Tags that carry OCI attributes the portable types have no field for. The
// server leaves them out of freeformTags.
const (
	OCIInternalTagPrefix   = "cloudemu:"
	OCITagDisplayName      = OCIInternalTagPrefix + "ociDisplayName"
	OCITagDNSLabel         = OCIInternalTagPrefix + "ociDnsLabel"
	OCITagProhibitPublicIP = OCIInternalTagPrefix + "ociProhibitPublicIpOnVnic"
)

// Directions of a network security group rule.
const (
	OCIDirectionIngress = "INGRESS"
	OCIDirectionEgress  = "EGRESS"
)

// ociRuleIDLen is the length of the ids OCI gives NSG rules.
const ociRuleIDLen = 20

// OCINetwork is the part of OCI Core Networking the portable driver cannot
// express.
type OCINetwork interface {
	CreateVCN(ctx context.Context, spec OCIVCNSpec) (*VPCInfo, error)
	FindVCNs(ctx context.Context, filter OCIVCNFilter) ([]VPCInfo, error)
	CreateServiceGateway(ctx context.Context, spec OCIServiceGatewaySpec) (*VPCEndpoint, error)

	CreatePublicIP(ctx context.Context, spec OCIPublicIPSpec) (*ElasticIP, error)
	// AssignPublicIP moves a public IP to a private IP. An empty privateIPID
	// unassigns it.
	AssignPublicIP(ctx context.Context, id, privateIPID string) error
	// DeletePublicIP unassigns a public IP and deletes it.
	DeletePublicIP(ctx context.Context, id string) error
	FindPrivateIPs(ctx context.Context, filter OCIPrivateIPFilter) ([]OCIPrivateIP, error)

	// AddNSGRules returns the rules as they were stored.
	AddNSGRules(ctx context.Context, nsgID string, rules []OCINSGRule) ([]OCINSGRule, error)
	RemoveNSGRules(ctx context.Context, nsgID string, ruleIDs []string) error
	// UpdateNSGRules replaces the rules the given ids name.
	UpdateNSGRules(ctx context.Context, nsgID string, rules []OCINSGRule) ([]OCINSGRule, error)

	// The Get operations refuse an unknown OCID with OCI's not-found.

	GetVCN(ctx context.Context, id string) (*VPCInfo, error)
	GetVCNSubnet(ctx context.Context, id string) (*SubnetInfo, error)
	GetVCNRouteTable(ctx context.Context, id string) (*RouteTable, error)
	GetSecurityList(ctx context.Context, id string) (*NetworkACL, error)
	GetNSG(ctx context.Context, id string) (*SecurityGroupInfo, error)
	GetInternetGateway(ctx context.Context, id string) (*InternetGateway, error)
	GetNATGateway(ctx context.Context, id string) (*NATGateway, error)
	GetServiceGateway(ctx context.Context, id string) (*VPCEndpoint, error)
	GetLocalPeeringGateway(ctx context.Context, id string) (*OCILocalPeeringGateway, error)
	GetDHCPOptions(ctx context.Context, id string) (*OCIDHCPOptions, error)
	GetPublicIP(ctx context.Context, id string) (*ElasticIP, error)
	GetPrivateIP(ctx context.Context, id string) (*OCIPrivateIP, error)
	GetVNIC(ctx context.Context, id string) (*OCIVNIC, error)
}

// OCIVCNSpec describes a new VCN. CIDRBlock and CIDRBlocks exclude each other.
type OCIVCNSpec struct {
	CompartmentID string
	CIDRBlock     string
	CIDRBlocks    []string
	Tags          map[string]string
	DefinedTags   map[string]map[string]string
}

// OCIVCNFilter narrows a VCN listing. Empty fields match everything.
type OCIVCNFilter struct {
	DisplayName string
	State       string
}

// OCIServiceGatewaySpec describes a new service gateway.
type OCIServiceGatewaySpec struct {
	CompartmentID string
	VCNID         string
	ServiceIDs    []string
	RouteTableID  string
	Tags          map[string]string
}

// OCIPublicIPSpec describes a new public IP. PrivateIPID assigns it at once.
type OCIPublicIPSpec struct {
	CompartmentID string
	Lifetime      string
	PrivateIPID   string
	Tags          map[string]string
}

// OCIPrivateIPFilter narrows a private IP listing, which names a VNIC or a
// subnet.
type OCIPrivateIPFilter struct {
	VNICID   string
	SubnetID string
	Address  string
}

// OCINSGRule is a rule of a network security group.
type OCINSGRule struct {
	ID     string
	Egress bool
	Rule   SecurityRule
}

// OCIRuleID derives the id OCI gives an NSG rule from what the rule says,
// because the portable rule has no id of its own.
func OCIRuleID(direction string, r *SecurityRule) string {
	key := strings.Join([]string{
		direction, r.Protocol, r.CIDR,
		strconv.Itoa(r.FromPort), strconv.Itoa(r.ToPort),
	}, "|")
	sum := sha256.Sum256([]byte(key))

	return hex.EncodeToString(sum[:])[:ociRuleIDLen]
}

// OCIVCNUpdates change a VCN after it was created, and move networking resources
// between compartments.
type OCIVCNUpdates interface {
	AddVCNCIDR(ctx context.Context, vcnID, cidr string) error
	RemoveVCNCIDR(ctx context.Context, vcnID, cidr string) error
	ChangeCompartment(ctx context.Context, id, compartmentID string) error
}

// OCIRuleReplacer replaces a whole rule list, as the updates of a route table and
// a security list do.
type OCIRuleReplacer interface {
	ReplaceRoutes(ctx context.Context, routeTableID string, routes []Route) error
	ReplaceNetworkACLRules(ctx context.Context, aclID string, rules []NetworkACLRule) error
}
