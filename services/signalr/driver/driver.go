// Package driver defines the contract for Azure SignalR Service
// (Microsoft.SignalRService/signalR): the ARM control plane of the instances.
//
// SignalR is Azure-only, so AWS and GCP have no counterpart. A get of a missing
// instance returns NotFound. A delete reports whether it existed, because ARM
// answers the delete of an absent resource with success.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.SignalRService"
	// ResourceType is the ARM resource type segment.
	ResourceType = "signalR"
	// DefaultVersion is the reported SignalR service version.
	DefaultVersion = "1.0"
	// ReasonInvalidResourceLocation is the ARM error reason returned when an
	// update attempts to change the immutable location of an existing resource.
	ReasonInvalidResourceLocation = "InvalidResourceLocation"
)

// The key types that RegenerateKey accepts, in any casing.
const (
	KeyTypePrimary   = "Primary"
	KeyTypeSecondary = "Secondary"
	KeyTypeSalt      = "Salt"
)

// SignalRService manages the SignalR instances.
//
//cloudemu:primary
type SignalRService interface {
	// CreateOrUpdate creates a new signalR resource or updates an existing one.
	// Computed fields (hostName, externalIP, ports, keys, identity ids) are minted
	// once at create and preserved across updates, so they stay stable. Location
	// is immutable in real Azure: updating an existing resource with a different
	// location returns a FailedPrecondition error with reason
	// ReasonInvalidResourceLocation, while keeping the stored spelling when the
	// same location is supplied in another casing. It returns the stored resource
	// and whether it was newly created.
	CreateOrUpdate(ctx context.Context, sub, rg, name string, in *Input) (SignalR, bool, error)
	// Get returns the resource, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (SignalR, error)
	// Restart restarts an existing resource, or returns NotFound if it is missing.
	// The emulator runs no workloads, so the stored resource is left unchanged.
	Restart(ctx context.Context, sub, rg, name string) error
	// RegenerateKey replaces the Primary or the Secondary access key of an existing
	// resource, or both for Salt, and returns the updated resource.
	RegenerateKey(ctx context.Context, sub, rg, name, keyType string) (SignalR, error)
	// Delete removes the resource, reporting whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// ListByResourceGroup returns every resource in the group, sorted by name.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]SignalR, error)
	// ListBySubscription returns every resource in the subscription, sorted by name.
	ListBySubscription(ctx context.Context, sub string) ([]SignalR, error)
}

// Sku is the pricing tier of a signalR resource. Name is required (e.g.
// Free_F1, Standard_S1, Premium_P1); Tier and Size are derived from Name to
// match what real Azure echoes back. Capacity is the unit count.
type Sku struct {
	Name     string `json:"name"`
	Tier     string `json:"tier,omitempty"`
	Size     string `json:"size,omitempty"`
	Capacity int    `json:"capacity,omitempty"`
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to a signalR resource. Type is one of
// SystemAssigned, UserAssigned or "SystemAssigned,UserAssigned". PrincipalID and
// TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// Cors is the cross-origin configuration.
type Cors struct {
	AllowedOrigins []string `json:"allowedOrigins,omitempty"`
}

// Feature is one SignalR feature flag (ServiceMode, EnableConnectivityLogs,
// EnableMessagingLogs, EnableLiveTrace, …). Stored verbatim so it round-trips.
type Feature struct {
	Flag       string            `json:"flag"`
	Value      string            `json:"value"`
	Properties map[string]string `json:"properties,omitempty"`
}

// UpstreamTemplate is one serverless upstream routing template.
type UpstreamTemplate struct {
	URLTemplate     string `json:"urlTemplate"`
	HubPattern      string `json:"hubPattern,omitempty"`
	EventPattern    string `json:"eventPattern,omitempty"`
	CategoryPattern string `json:"categoryPattern,omitempty"`
}

// SignalR is a stored Microsoft.SignalRService/signalR resource. Subscription,
// ResourceGroup and Name preserve the caller's casing; the computed fields are
// minted at create. Only RegenerateKey changes the keys.
type SignalR struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Kind          string            `json:"kind,omitempty"`
	Sku           *Sku              `json:"sku,omitempty"`
	Identity      *Identity         `json:"identity,omitempty"`

	Cors                 *Cors              `json:"cors,omitempty"`
	Features             []Feature          `json:"features,omitempty"`
	Upstream             []UpstreamTemplate `json:"upstream,omitempty"`
	PublicNetworkAccess  string             `json:"publicNetworkAccess,omitempty"`
	DisableLocalAuth     *bool              `json:"disableLocalAuth,omitempty"`
	DisableAadAuth       *bool              `json:"disableAadAuth,omitempty"`
	TLSClientCertEnabled *bool              `json:"tlsClientCertEnabled,omitempty"`
	ServerlessTimeout    int                `json:"serverlessTimeout,omitempty"`

	HostName          string `json:"hostName"`
	ExternalIP        string `json:"externalIP"`
	PublicPort        int    `json:"publicPort"`
	ServerPort        int    `json:"serverPort"`
	Version           string `json:"version"`
	ProvisioningState string `json:"provisioningState"`
	PrimaryKey        string `json:"primaryKey"`
	SecondaryKey      string `json:"secondaryKey"`
	CreatedAt         string `json:"createdAt,omitempty"`
}

// ARMID returns the fully-qualified ARM resource id.
func (s *SignalR) ARMID() string {
	return idgen.AzureID(s.Subscription, s.ResourceGroup, ProviderNamespace, ResourceType, s.Name)
}

// PrimaryConnectionString is the connection string built from the primary key.
func (s *SignalR) PrimaryConnectionString() string {
	return connectionString(s.HostName, s.PrimaryKey)
}

// SecondaryConnectionString is the connection string built from the secondary key.
func (s *SignalR) SecondaryConnectionString() string {
	return connectionString(s.HostName, s.SecondaryKey)
}

// Input carries the mutable fields of a create/update request.
type Input struct {
	Location             string
	Tags                 map[string]string
	Kind                 string
	Sku                  *Sku
	Identity             *Identity
	Cors                 *Cors
	Features             []Feature
	Upstream             []UpstreamTemplate
	PublicNetworkAccess  string
	DisableLocalAuth     *bool
	DisableAadAuth       *bool
	TLSClientCertEnabled *bool
	ServerlessTimeout    *int
}

// connectionString builds the SignalR connection string for a host and key.
func connectionString(host, accessKey string) string {
	return "Endpoint=https://" + host + ";AccessKey=" + accessKey + ";Version=" + DefaultVersion + ";"
}
