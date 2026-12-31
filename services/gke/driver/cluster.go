package driver

import (
	"encoding/json"
	"time"
)

// Cluster is the in-memory representation of a GKE cluster. The shape mirrors
// only the fields the SDK round-trip cares about; the handler layer maps
// these to the wire shape google.golang.org/api/container/v1.Cluster expects.
type Cluster struct {
	Name              string
	ID                string
	Location          string
	Description       string
	Network           string
	Subnetwork        string
	InitialNodeCount  int64
	NodeIPv4CIDRSize  int64
	ClusterIPv4CIDR   string
	ServicesIPv4CIDR  string
	ControlPlaneIP    string
	LoggingService    string
	MonitoringService string
	LegacyAbacEnabled bool
	// Etag changes on every cluster mutation; Revision drives it.
	Etag     string
	Revision int64
	// Locations are the zones the cluster's nodes span.
	Locations      []string
	MasterUsername string
	// NodeConfig is the effective node configuration of the cluster's default
	// pool, frozen at creation. Real GKE returns cluster.nodeConfig on every
	// read (it survives even a remove-default-node-pool deletion), and the
	// Terraform google provider reads google_container_cluster.node_config from
	// it: a missing cluster.nodeConfig makes the provider see the whole
	// node_config block vanish and force-replace the cluster on the next plan.
	NodeConfig       NodeConfigSpec
	ResourceLabels   map[string]string
	LabelFingerprint string // opaque hash of ResourceLabels; computed on read.
	IPRotationActive bool
	NodePoolNames    []string
	Status           string
	MasterVersion    string
	NodeVersion      string
	CreatedAt        time.Time

	// Cluster-level blocks a create request carries, stored with the values GKE
	// computes (ip ranges, private endpoints, default addons) filled in.
	IPAllocationPolicy             *IPAllocationPolicy
	PrivateClusterConfig           *PrivateClusterConfig
	ReleaseChannel                 *ReleaseChannel
	WorkloadIdentityConfig         *WorkloadIdentityConfig
	Autopilot                      *Autopilot
	MasterAuthorizedNetworksConfig *MasterAuthorizedNetworksConfig
	AddonsConfig                   map[string]json.RawMessage
	NetworkConfigExtra             map[string]json.RawMessage
	Extra                          map[string]json.RawMessage
}

// NetworkPolicy is the cluster networkPolicy block.
type NetworkPolicy struct {
	Provider string `json:"provider,omitempty"`
	Enabled  bool   `json:"enabled"`
}

// IPAllocationPolicy mirrors container/v1.IPAllocationPolicy.
type IPAllocationPolicy struct {
	UseIPAliases               bool            `json:"useIpAliases,omitempty"`
	UseRoutes                  bool            `json:"useRoutes,omitempty"`
	CreateSubnetwork           bool            `json:"createSubnetwork,omitempty"`
	SubnetworkName             string          `json:"subnetworkName,omitempty"`
	ClusterSecondaryRangeName  string          `json:"clusterSecondaryRangeName,omitempty"`
	ServicesSecondaryRangeName string          `json:"servicesSecondaryRangeName,omitempty"`
	ClusterIPv4CIDRBlock       string          `json:"clusterIpv4CidrBlock,omitempty"`
	ServicesIPv4CIDRBlock      string          `json:"servicesIpv4CidrBlock,omitempty"`
	ClusterIPv4CIDR            string          `json:"clusterIpv4Cidr,omitempty"`
	ServicesIPv4CIDR           string          `json:"servicesIpv4Cidr,omitempty"`
	NodeIPv4CIDRBlock          string          `json:"nodeIpv4CidrBlock,omitempty"`
	NodeIPv4CIDR               string          `json:"nodeIpv4Cidr,omitempty"`
	StackType                  string          `json:"stackType,omitempty"`
	IPv6AccessType             string          `json:"ipv6AccessType,omitempty"`
	PodCIDROverprovisionConfig json.RawMessage `json:"podCidrOverprovisionConfig,omitempty"`
	AdditionalPodRangesConfig  json.RawMessage `json:"additionalPodRangesConfig,omitempty"`
	AdditionalIPRangesConfigs  json.RawMessage `json:"additionalIpRangesConfigs,omitempty"`
	AutoIpamConfig             json.RawMessage `json:"autoIpamConfig,omitempty"`
	NetworkTierConfig          json.RawMessage `json:"networkTierConfig,omitempty"`
}

// PrivateClusterConfig mirrors container/v1.PrivateClusterConfig. PrivateEndpoint,
// PublicEndpoint and PeeringName are server-computed.
type PrivateClusterConfig struct {
	EnablePrivateNodes       bool            `json:"enablePrivateNodes,omitempty"`
	EnablePrivateEndpoint    bool            `json:"enablePrivateEndpoint,omitempty"`
	MasterIPv4CIDRBlock      string          `json:"masterIpv4CidrBlock,omitempty"`
	PrivateEndpoint          string          `json:"privateEndpoint,omitempty"`
	PublicEndpoint           string          `json:"publicEndpoint,omitempty"`
	PeeringName              string          `json:"peeringName,omitempty"`
	MasterGlobalAccessConfig json.RawMessage `json:"masterGlobalAccessConfig,omitempty"`
	PrivateEndpointSubnet    string          `json:"privateEndpointSubnetwork,omitempty"`
}

// ReleaseChannel mirrors container/v1.ReleaseChannel.
type ReleaseChannel struct {
	Channel string `json:"channel,omitempty"`
}

// WorkloadIdentityConfig mirrors container/v1.WorkloadIdentityConfig.
type WorkloadIdentityConfig struct {
	WorkloadPool string `json:"workloadPool,omitempty"`
}

// Autopilot mirrors container/v1.Autopilot.
type Autopilot struct {
	Enabled                   bool            `json:"enabled"`
	WorkloadPolicyConfig      json.RawMessage `json:"workloadPolicyConfig,omitempty"`
	ClusterPolicyConfig       json.RawMessage `json:"clusterPolicyConfig,omitempty"`
	PrivilegedAdmissionConfig json.RawMessage `json:"privilegedAdmissionConfig,omitempty"`
}

// MasterAuthorizedNetworksConfig mirrors container/v1.MasterAuthorizedNetworksConfig.
type MasterAuthorizedNetworksConfig struct {
	Enabled                     bool            `json:"enabled"`
	CIDRBlocks                  []CIDRBlock     `json:"cidrBlocks,omitempty"`
	GCPPublicCIDRsAccessEnabled *bool           `json:"gcpPublicCidrsAccessEnabled,omitempty"`
	PrivateEndpointEnforcement  json.RawMessage `json:"privateEndpointEnforcementEnabled,omitempty"`
}

// CIDRBlock mirrors container/v1.CidrBlock.
type CIDRBlock struct {
	CIDRBlock   string `json:"cidrBlock,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
}

// ClusterFeatures groups the cluster-level blocks a create request may carry
// and an update may change. Nil means the request omitted the block.
type ClusterFeatures struct {
	IPAllocationPolicy             *IPAllocationPolicy
	PrivateClusterConfig           *PrivateClusterConfig
	ReleaseChannel                 *ReleaseChannel
	WorkloadIdentityConfig         *WorkloadIdentityConfig
	Autopilot                      *Autopilot
	MasterAuthorizedNetworksConfig *MasterAuthorizedNetworksConfig
	// AddonsConfig is keyed by addon name (httpLoadBalancing, ...), each value
	// the raw addon object.
	AddonsConfig map[string]json.RawMessage
	// NetworkConfig carries the requested networkConfig sub-fields except the
	// computed network/subnetwork.
	NetworkConfig map[string]json.RawMessage
	// Extra holds other top-level cluster blocks round-tripped verbatim.
	Extra map[string]json.RawMessage
}

// CreateClusterInput captures the subset of CreateCluster we honor.
type CreateClusterInput struct {
	Name        string
	Location    string
	Description string
	Network     string
	Subnetwork  string
	// InitialNodeCount is a pointer so an explicitly-requested 0 (autoscale
	// from zero) is distinguishable from an absent field. nil = unset →
	// bootstrap the GKE default; non-nil (including *0) is honored verbatim.
	InitialNodeCount  *int64
	LoggingService    string
	MonitoringService string
	ResourceLabels    map[string]string
	NodeConfig        *NodeConfigSpec
	NodePools         []NodePoolSpec
	// InitialClusterVersion is the requested master (and node) version: exact,
	// a prefix like "1.30", or "latest". Empty uses the release channel default.
	InitialClusterVersion string
	Features              *ClusterFeatures
	// Locations are the requested node zones; empty uses the location default.
	Locations []string
}

// UpdateClusterInput is the subset of UpdateCluster we honor.
type UpdateClusterInput struct {
	LoggingService    string
	MonitoringService string
	NodeVersion       string
	MasterVersion     string
	ResourceLabels    map[string]string
	// Locations is desiredLocations: the node zones of the cluster and its pools.
	Locations []string
	// Blocks changed in place (ClusterUpdate desired* fields); nil leaves the
	// current value.
	ReleaseChannel                 *ReleaseChannel
	MasterAuthorizedNetworksConfig *MasterAuthorizedNetworksConfig
	WorkloadIdentityConfig         *WorkloadIdentityConfig
	AddonsConfig                   map[string]json.RawMessage
	// ControlPlaneEndpointsConfig is the raw desiredControlPlaneEndpointsConfig
	// (newer providers send authorized networks through it).
	ControlPlaneEndpointsConfig json.RawMessage
	// Patches replace individual cluster fields; RemovePodRanges drops
	// additional pod ranges by name.
	Patches         []FieldPatch
	RemovePodRanges []string
	// ImageType, NodeImage and Autoscaling apply to the pool NodePoolID names.
	ImageType   string
	NodeImage   json.RawMessage
	Autoscaling *PoolAutoscaling
	// NodePoolID scopes a desiredNodeVersion roll to a single pool; empty
	// rolls every pool in the cluster (real GKE ClusterUpdate semantics).
	NodePoolID string
}

// PoolAutoscaling is a node pool's autoscaling block.
type PoolAutoscaling struct {
	Enabled      bool
	MinNodeCount int64
	MaxNodeCount int64
}

// FieldPatch replaces the cluster field at Path, named by its API JSON keys,
// e.g. ["nodePoolAutoConfig", "networkTags"].
type FieldPatch struct {
	Path  []string
	Value json.RawMessage
}
