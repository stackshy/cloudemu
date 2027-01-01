// Package driver holds the types of Azure Communication Services
// (Microsoft.Communication/communicationServices) implementations: the resource,
// its connection strings and the input that writes it. It is an Azure-only
// service, so it has a single provider implementation.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.Communication"
	// ResourceType is the ARM resource type segment.
	ResourceType = "communicationServices"
)

// CommunicationServices manages the communication services resources.
//
//cloudemu:primary
type CommunicationServices interface {
	// CreateOrUpdate creates a new communicationServices resource or updates an
	// existing one. The computed fields (hostName, immutableResourceId, keys,
	// identity ids) are minted once at create and preserved across updates, so they
	// stay stable. Location is always "global" and dataLocation is immutable: both
	// are preserved on update. It returns the stored resource and whether it was
	// newly created.
	CreateOrUpdate(ctx context.Context, sub, rg, name string, in *Input) (Communication, bool, error)
	// Get returns the resource, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (Communication, error)
	// Delete removes the resource, reporting whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// ListByResourceGroup returns every resource in the group, sorted by name.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]Communication, error)
	// ListBySubscription returns every resource in the subscription, sorted by name.
	ListBySubscription(ctx context.Context, sub string) ([]Communication, error)
	// RegenerateKey rotates either the Primary or Secondary access key of an
	// existing resource and returns the updated resource.
	RegenerateKey(ctx context.Context, sub, rg, name, keyType string) (Communication, error)
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to a communicationServices resource.
// Type is one of SystemAssigned, UserAssigned or "SystemAssigned,UserAssigned".
// PrincipalID and TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// Communication is a stored Microsoft.Communication/communicationServices
// resource. Subscription, ResourceGroup and Name preserve the caller's casing;
// the computed fields are minted at create and never regenerated on a read.
type Communication struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Identity      *Identity         `json:"identity,omitempty"`

	DataLocation      string   `json:"dataLocation"`
	NotificationHubID string   `json:"notificationHubId,omitempty"`
	LinkedDomains     []string `json:"linkedDomains,omitempty"`

	HostName            string `json:"hostName"`
	ImmutableResourceID string `json:"immutableResourceId"`
	Version             string `json:"version"`
	ProvisioningState   string `json:"provisioningState"`
	PrimaryKey          string `json:"primaryKey"`
	SecondaryKey        string `json:"secondaryKey"`
}

// ARMID returns the fully-qualified ARM resource id.
func (s *Communication) ARMID() string {
	return idgen.AzureID(s.Subscription, s.ResourceGroup, ProviderNamespace, ResourceType, s.Name)
}

// PrimaryConnectionString is the connection string built from the primary key.
func (s *Communication) PrimaryConnectionString() string {
	return connectionString(s.HostName, s.PrimaryKey)
}

// SecondaryConnectionString is the connection string built from the secondary key.
func (s *Communication) SecondaryConnectionString() string {
	return connectionString(s.HostName, s.SecondaryKey)
}

// Input carries the mutable fields of a create/update request. DataLocation is
// consumed only at create (it is immutable) and ignored on update.
type Input struct {
	Tags              map[string]string
	Identity          *Identity
	DataLocation      string
	NotificationHubID string
	LinkedDomains     []string
}

// connectionString builds the Communication Services connection string for a
// host and key, matching the real "endpoint=https://<host>/;accesskey=<key>"
// shape.
func connectionString(host, accessKey string) string {
	return "endpoint=https://" + host + "/;accesskey=" + accessKey
}
