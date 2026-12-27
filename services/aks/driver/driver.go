// Package driver holds the types of Azure Kubernetes Service (AKS)
// implementations: managed clusters, their agent pools and maintenance
// configurations, the inputs that write them, and their ARM resource ids. AKS
// is an Azure-only service, so it has a single provider implementation.
package driver

import (
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// armProvider is the ARM provider namespace of a cluster id.
	armProvider = "Microsoft.ContainerService"
	// resourceManagedClstr is the ARM cluster resource type segment.
	resourceManagedClstr = "managedClusters"
)

// ManagedCluster is the in-memory representation of an AKS cluster.
type ManagedCluster struct {
	Name          string
	ResourceGroup string
	// Subscription is the subscription the cluster was created in. Empty on a
	// cluster a Go library caller created without one.
	Subscription      string
	Location          string
	KubernetesVersion string
	DNSPrefix         string
	FQDN              string
	NodeResourceGroup string
	ProvisioningState string
	PowerState        string
	// Tier is the cluster SKU tier (Free / Standard / Premium), the uptime-SLA
	// cost input a discoverer reads from `sku.tier`.
	Tier           string
	Tags           map[string]string
	AgentPoolNames []string

	// NetworkProfile echoes properties.networkProfile. When a create omits it,
	// the mock stores the standard AKS defaults (see defaultNetworkProfile);
	// otherwise it stores exactly the submitted values so a read round-trips.
	NetworkProfile NetworkProfile

	// EnableRBAC mirrors properties.enableRBAC; defaults to true, the AKS
	// default when a create omits it.
	EnableRBAC bool
	// Identity echoes the managed-identity block. IdentityType is
	// "SystemAssigned" / "UserAssigned" / "None"/""; PrincipalID and TenantID
	// are populated for a system-assigned identity.
	IdentityType string
	PrincipalID  string
	TenantID     string
	// UserAssignedIdentities echoes identity.userAssignedIdentities: the ARM
	// resource ID of each assigned identity mapped to its synthesized
	// principal/client pair. Populated only for a UserAssigned identity.
	UserAssignedIdentities map[string]UserAssignedIdentity

	// OIDCIssuerEnabled mirrors properties.oidcIssuerProfile.enabled.
	// OIDCIssuerURL is the issuer AKS assigns when the profile is first
	// enabled; it is minted once and kept for the life of the cluster.
	OIDCIssuerEnabled bool
	OIDCIssuerURL     string

	// AADProfile is the Microsoft Entra integration, nil without one. Nothing
	// changes a stored profile in place.
	AADProfile *AADProfile `json:",omitempty"`
	// DisableLocalAccounts mirrors properties.disableLocalAccounts: the static
	// credentials of the cluster are refused and no longer handed out.
	DisableLocalAccounts bool `json:",omitempty"`

	CreatedAt time.Time
	UpdatedAt time.Time
}

// UserAssignedIdentity is the synthesized principal/client pair echoed for a
// single user-assigned managed identity.
type UserAssignedIdentity struct {
	PrincipalID string
	ClientID    string
}

// NetworkProfile captures the cluster network configuration echoed back on read.
// A pointer to it on ClusterInput distinguishes "caller omitted networkProfile"
// (nil → synthesize defaults) from "caller submitted it" (echo verbatim). Only
// the sub-keys the emulator models live here; any sub-key a caller sets but the
// emulator does not model still round-trips through the property overlay.
type NetworkProfile struct {
	NetworkPlugin   string
	NetworkPolicy   string
	ServiceCidr     string
	DNSServiceIP    string
	PodCidr         string
	LoadBalancerSKU string
	OutboundType    string
}

// AgentPool is a node pool attached to a managed cluster.
type AgentPool struct {
	Name              string
	ClusterName       string
	ResourceGroup     string
	Count             int32
	VMSize            string
	OSDiskSizeGB      int32
	OSType            string
	Mode              string
	OrchestratorVer   string
	ProvisioningState string
	// ScaleSetPriority is Regular or Spot, the Spot marker a discoverer reads
	// for Spot node-pool pricing.
	ScaleSetPriority string
	NodeLabels       map[string]string
	NodeTaints       []string
	// MaxPods, OSDiskType, Type, PowerState and NodeImageVersion are the
	// computed pool fields the real API always returns; the emulator synthesizes
	// standard defaults when a create omits them.
	MaxPods          int32
	OSDiskType       string
	Type             string
	PowerState       string
	NodeImageVersion string
	// Advanced pool fields Terraform's default_node_pool commonly submits. They
	// are echoed exactly as submitted (nil/empty when omitted) so a read
	// round-trips; the emulator synthesizes no defaults for them.
	AvailabilityZones  []string
	EnableAutoScaling  *bool
	MinCount           *int32
	MaxCount           *int32
	VnetSubnetID       string
	OSSKU              string
	EnableNodePublicIP *bool
	// Additional default_node_pool fields Terraform commonly submits inline.
	// Echoed verbatim so an inline submission round-trips the same as a
	// standalone pool; the emulator synthesizes no defaults for them.
	UpgradeSettings        *AgentPoolUpgradeSettings
	Tags                   map[string]string
	EnableFIPS             *bool
	SpotMaxPrice           *float32
	ScaleSetEvictionPolicy string
	NodePublicIPPrefixID   string
	KubeletDiskType        string
	KubeletConfig          map[string]any
	LinuxOSConfig          map[string]any

	CreatedAt time.Time
	UpdatedAt time.Time
}

// AgentPoolUpgradeSettings mirrors the subset of
// armcontainerservice.AgentPoolUpgradeSettings the emulator round-trips.
type AgentPoolUpgradeSettings struct {
	MaxSurge                  string
	DrainTimeoutInMinutes     *int32
	NodeSoakDurationInMinutes *int32
}

// MaintenanceConfig is a maintenance window attached to a managed cluster.
type MaintenanceConfig struct {
	Name          string
	ClusterName   string
	ResourceGroup string
	Properties    map[string]any

	CreatedAt time.Time
	UpdatedAt time.Time
}

// ClusterResourceID constructs the canonical ARM resource ID for a managed
// cluster.
func ClusterResourceID(subscription, rg, name string) string {
	return idgen.AzureID(subscription, rg, armProvider, resourceManagedClstr, name)
}

// AgentPoolResourceID constructs the canonical ARM resource ID for an
// agent pool nested under a managed cluster.
func AgentPoolResourceID(subscription, rg, cluster, pool string) string {
	return ClusterResourceID(subscription, rg, cluster) + "/agentPools/" + pool
}

// MaintenanceConfigResourceID constructs the canonical ARM resource ID for a
// maintenance configuration nested under a managed cluster.
func MaintenanceConfigResourceID(subscription, rg, cluster, name string) string {
	return ClusterResourceID(subscription, rg, cluster) + "/maintenanceConfigurations/" + name
}

// AADProfile is the Microsoft Entra integration of a cluster.
type AADProfile struct {
	Managed             bool
	EnableAzureRBAC     bool
	AdminGroupObjectIDs []string
	TenantID            string
}

// CredentialRole says whose kubeconfig ListClusterCredentials returns.
type CredentialRole string

// Credential roles.
const (
	CredentialAdmin          CredentialRole = "clusterAdmin"
	CredentialUser           CredentialRole = "clusterUser"
	CredentialMonitoringUser CredentialRole = "clusterMonitoringUser"
)

// CredentialFormatAzure is the kubeconfig format with the old azure auth
// provider. Every other one runs kubelogin.
const CredentialFormatAzure = "azure"

// ReasonLocalAccountsDisabled is the reason of the FailedPrecondition error for
// a static credential of a cluster without local accounts.
const ReasonLocalAccountsDisabled = "LocalAccountsDisabled"

// ClusterInput captures the mutable fields of a CreateOrUpdate call.
type ClusterInput struct {
	Subscription      string
	ResourceGroup     string
	Name              string
	Location          string
	KubernetesVersion string
	DNSPrefix         string
	NodeResourceGroup string
	// Tier is the cluster SKU tier (Free / Standard / Premium); defaults to Free.
	Tier string
	Tags map[string]string
	// IdentityPresent is true when the PUT body carried an identity block. When
	// false on an update, the stored identity is preserved untouched.
	IdentityPresent bool
	// IdentityType echoes the managed-identity block: "SystemAssigned",
	// "UserAssigned", "None" or "".
	IdentityType string
	// UserAssignedIdentityIDs are the ARM resource IDs submitted under
	// identity.userAssignedIdentities; the mock synthesizes a principal/client
	// pair for each. Only meaningful when IdentityType includes "UserAssigned".
	UserAssignedIdentityIDs []string
	// EnableRBAC mirrors properties.enableRBAC. Nil means "not submitted", which
	// the mock resolves to the AKS default (true).
	EnableRBAC *bool
	// NetworkProfile mirrors properties.networkProfile. Nil means "not
	// submitted", which the mock resolves to the AKS defaults; a non-nil value
	// is echoed verbatim so a read round-trips the submitted configuration.
	NetworkProfile *NetworkProfile
	// OIDCIssuerEnabled mirrors properties.oidcIssuerProfile.enabled. Nil means
	// "not submitted", which keeps the stored value (false on a create).
	OIDCIssuerEnabled *bool
	// AADProfile mirrors properties.aadProfile. Nil means "not submitted": the
	// integration cannot be removed from a cluster.
	AADProfile *AADProfile
	// DisableLocalAccounts mirrors properties.disableLocalAccounts. Nil means
	// "not submitted", which keeps the stored value (false on a create).
	DisableLocalAccounts *bool
	// AgentPools may be nil for an empty cluster; otherwise these are the
	// pools shipped inline at create time (system pool typically).
	AgentPools []AgentPoolInput
}

// AgentPoolInput captures the mutable fields of an AgentPool CreateOrUpdate.
type AgentPoolInput struct {
	Name string
	// Count is a pointer so an explicit count of 0 (scale-to-zero on a user
	// pool) is distinguishable from an omitted count. Nil means "not submitted"
	// and the mock applies the standard default node count.
	Count            *int32
	VMSize           string
	OSDiskSizeGB     int32
	OSType           string
	Mode             string
	OrchestratorVer  string
	ScaleSetPriority string
	NodeLabels       map[string]string
	NodeTaints       []string
	// MaxPods is the submitted max-pods-per-node; 0 means "not submitted" and
	// the mock applies the standard default.
	MaxPods int32
	// OSDiskType (Managed / Ephemeral) and Type (VirtualMachineScaleSets /
	// AvailabilitySet) round-trip when submitted; the mock applies the standard
	// default only when the field is empty.
	OSDiskType string
	Type       string
	// Advanced pool fields (autoscaler bounds, availability zones, subnet, OS
	// SKU, public-IP flag) echoed verbatim; nil/empty when omitted.
	AvailabilityZones  []string
	EnableAutoScaling  *bool
	MinCount           *int32
	MaxCount           *int32
	VnetSubnetID       string
	OSSKU              string
	EnableNodePublicIP *bool
	// Additional default_node_pool fields echoed verbatim; nil/empty when
	// omitted so a read round-trips exactly what was submitted.
	UpgradeSettings        *AgentPoolUpgradeSettings
	Tags                   map[string]string
	EnableFIPS             *bool
	SpotMaxPrice           *float32
	ScaleSetEvictionPolicy string
	NodePublicIPPrefixID   string
	KubeletDiskType        string
	KubeletConfig          map[string]any
	LinuxOSConfig          map[string]any
}
