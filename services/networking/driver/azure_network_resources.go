package driver

import "context"

// Microsoft.Network resource types whose properties carry no cross-resource
// state cloudemu has to model: network watchers, DDoS protection plans,
// virtual WANs, IP groups and service endpoint policies. The Azure provider
// keeps their properties verbatim (with per-type validation and defaults)
// through this OPTIONAL, type-asserted capability. AWS and GCP do not
// implement it.
const (
	AzureTypeNetworkWatchers         = "networkWatchers"
	AzureTypeDdosProtectionPlans     = "ddosProtectionPlans"
	AzureTypeVirtualWans             = "virtualWans"
	AzureTypeIPGroups                = "ipGroups"
	AzureTypeServiceEndpointPolicies = "serviceEndpointPolicies"
)

// AzureNetworkResource is one resource of the types above, addressed by
// (Type, ResourceGroup, Name). Properties is the ARM properties object without
// its read-only fields; ResourceGUID is assigned on create and kept across
// updates.
type AzureNetworkResource struct {
	Type          string
	Name          string
	ResourceGroup string
	Location      string
	Tags          map[string]string
	Properties    map[string]any
	ResourceGUID  string

	// Subscription is the subscription of the resource group.
	Subscription string
}

// AzureNetworkResources is the Azure-only store for those resource types.
// Type is one of the AzureType* constants; an empty resourceGroup on List
// means subscription-wide.
type AzureNetworkResources interface {
	// PutAzureNetworkResource validates res, applies the type's defaults and
	// creates or replaces it, reporting whether it was created.
	PutAzureNetworkResource(ctx context.Context, res AzureNetworkResource) (stored AzureNetworkResource, created bool, err error)
	// GetAzureNetworkResource returns one resource, or NotFound.
	GetAzureNetworkResource(ctx context.Context, resourceType, resourceGroup, name string) (AzureNetworkResource, error)
	// DeleteAzureNetworkResource removes one resource, or returns NotFound.
	DeleteAzureNetworkResource(ctx context.Context, resourceType, resourceGroup, name string) error
	// ListAzureNetworkResources returns the resources of one type in a
	// resource group (or all groups), ordered by key.
	ListAzureNetworkResources(ctx context.Context, resourceType, resourceGroup string) []AzureNetworkResource
}
