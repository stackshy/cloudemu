package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/azureidentity"
)

// ServiceConfig describes a search service to create or update.
type ServiceConfig struct {
	Name             string
	ResourceGroup    string
	Location         string
	SKUName          string // free | basic | standard | standard2 | standard3 | storage_optimized_l1 | ...
	ReplicaCount     int
	PartitionCount   int
	HostingMode      string // default | highDensity
	DisableLocalAuth *bool
	Identity         *azureidentity.Identity
	Tags             map[string]string
}

// Service is a Microsoft.Search/searchServices resource.
type Service struct {
	ID                string
	Name              string
	ResourceGroup     string
	Location          string
	SKUName           string
	ReplicaCount      int
	PartitionCount    int
	HostingMode       string
	DisableLocalAuth  bool
	Identity          *azureidentity.Identity `json:",omitempty"`
	Endpoint          string
	Status            string
	ProvisioningState string
	UpgradeAvailable  string
	ServiceUpgradedAt string
	Tags              map[string]string
	CreatedAt         string

	// Subscription is the subscription of the resource group.
	Subscription string
}

// AdminKeys holds the primary/secondary admin keys for a service.
type AdminKeys struct {
	Primary   string
	Secondary string
}

// QueryKey is a read-only query key for a service.
type QueryKey struct {
	Name string
	Key  string
}

// SharedPrivateLink is a shared private-link resource under a service.
type SharedPrivateLink struct {
	ID                string
	Name              string
	GroupID           string
	PrivateLinkID     string
	RequestMessage    string
	Status            string // Pending | Approved | Rejected | Disconnected
	ProvisioningState string
}

// PrivateEndpointConnection is a private-endpoint connection under a service.
type PrivateEndpointConnection struct {
	ID                string
	Name              string
	Status            string
	Description       string
	ProvisioningState string
}

// PrivateEndpointConnectionConfig describes a private-endpoint connection update.
type PrivateEndpointConnectionConfig struct {
	Status      string
	Description string
}

// ServiceUpdate carries the mutable fields of a search service PATCH.
type ServiceUpdate struct {
	ReplicaCount     int
	PartitionCount   int
	DisableLocalAuth *bool
	Identity         *azureidentity.Identity
	Tags             map[string]string
}

// PrivateLinkResource describes a supported private link resource type for a search service.
type PrivateLinkResource struct {
	ID                string
	Name              string
	GroupID           string
	RequiredMembers   []string
	RequiredZoneNames []string
}

// NSPConfiguration describes a network security perimeter configuration on a search service.
type NSPConfiguration struct {
	ID                string
	Name              string
	ProvisioningState string
	PerimeterID       string
	PerimeterLocation string
	PerimeterGUID     string
	AssociationName   string
	AccessMode        string
	ProfileName       string
}

// QuotaUsage reports the current subscription usage and limit for a search SKU in a region.
type QuotaUsage struct {
	ID             string
	Unit           string
	CurrentValue   int32
	Limit          int32
	Name           string
	LocalizedValue string
}

// NameAvailability reports whether a search service name is valid and unused.
type NameAvailability struct {
	Available bool
	Reason    string
	Message   string
}

// SearchControl is the Microsoft.Search ARM control-plane surface.
type SearchControl interface {
	CreateService(ctx context.Context, cfg ServiceConfig) (*Service, error)
	GetService(ctx context.Context, resourceGroup, name string) (*Service, error)
	DeleteService(ctx context.Context, resourceGroup, name string) error
	UpdateService(ctx context.Context, resourceGroup, name string, replicas, partitions int, tags map[string]string) (*Service, error)
	PatchService(ctx context.Context, resourceGroup, name string, upd ServiceUpdate) (*Service, error)
	ListServicesByResourceGroup(ctx context.Context, resourceGroup string) ([]Service, error)
	ListServices(ctx context.Context) ([]Service, error)

	ListAdminKeys(ctx context.Context, resourceGroup, name string) (*AdminKeys, error)
	RegenerateAdminKey(ctx context.Context, resourceGroup, name, which string) (*AdminKeys, error)
	ListQueryKeys(ctx context.Context, resourceGroup, name string) ([]QueryKey, error)
	CreateQueryKey(ctx context.Context, resourceGroup, name, keyName string) (*QueryKey, error)
	DeleteQueryKey(ctx context.Context, resourceGroup, name, key string) error

	PutSharedPrivateLink(ctx context.Context, resourceGroup, name, linkName, groupID, privateLinkID string) (*SharedPrivateLink, error)
	GetSharedPrivateLink(ctx context.Context, resourceGroup, name, linkName string) (*SharedPrivateLink, error)
	DeleteSharedPrivateLink(ctx context.Context, resourceGroup, name, linkName string) error
	ListSharedPrivateLinks(ctx context.Context, resourceGroup, name string) ([]SharedPrivateLink, error)

	PutPrivateEndpointConnection(ctx context.Context, resourceGroup, name, connName, status string) (*PrivateEndpointConnection, error)
	UpsertPrivateEndpointConnection(
		ctx context.Context, resourceGroup, name, connName string, cfg PrivateEndpointConnectionConfig,
	) (*PrivateEndpointConnection, error)
	GetPrivateEndpointConnection(ctx context.Context, resourceGroup, name, connName string) (*PrivateEndpointConnection, error)
	DeletePrivateEndpointConnection(ctx context.Context, resourceGroup, name, connName string) error
	ListPrivateEndpointConnections(ctx context.Context, resourceGroup, name string) ([]PrivateEndpointConnection, error)

	ListPrivateLinkResources(ctx context.Context, resourceGroup, name string) ([]PrivateLinkResource, error)

	GetNSPConfiguration(ctx context.Context, resourceGroup, name, configName string) (*NSPConfiguration, error)
	ListNSPConfigurations(ctx context.Context, resourceGroup, name string) ([]NSPConfiguration, error)
	ReconcileNSPConfiguration(ctx context.Context, resourceGroup, name, configName string) error

	UpgradeService(ctx context.Context, resourceGroup, name string) (*Service, error)
	ListUsagesBySubscription(ctx context.Context, location string) ([]QuotaUsage, error)
	GetUsageBySubscriptionSKU(ctx context.Context, location, skuName string) (*QuotaUsage, error)
	CheckNameAvailability(ctx context.Context, name, resourceType string) (*NameAvailability, error)
}
