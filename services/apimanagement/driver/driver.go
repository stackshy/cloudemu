// Package driver holds the types of Azure API Management
// (Microsoft.ApiManagement/service) implementations: services, soft-deleted
// services, their child resources and the errors that have their own ARM code.
// It is an Azure-only service, so it has a single provider implementation.
package driver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.ApiManagement"
	// ServiceType is the ARM service resource-type segment.
	ServiceType = "service"
	// HostSuffix is the DNS suffix every API Management endpoint lives under.
	HostSuffix = ".azure-api.net"
)

// Sentinels the HTTP layer maps to APIM's specific ARM error codes. Each is
// joined onto a canonical cerrors value, so cerrors.GetCode/Message still work.
var (
	// ErrNameNotAvailable: the service name (a global *.azure-api.net DNS
	// label) is already used by another live service.
	ErrNameNotAvailable = errors.New("api management service name not available")
	// ErrSoftDeleted: the name belongs to a soft-deleted service that must be
	// recovered (properties.restore) or purged first.
	ErrSoftDeleted = errors.New("api management service is soft-deleted")
	// ErrLocationMismatch: a PUT on an existing service names a different
	// location, which is immutable.
	ErrLocationMismatch = errors.New("api management service location is immutable")
)

// APIManagement manages the services.
//
//cloudemu:primary
type APIManagement interface {
	DeletedServices
	ServiceChildren

	// CreateOrUpdateService creates a new service or replaces an existing one (ARM
	// PUT semantics: tags, zones, identity and the properties block are replaced
	// wholesale). The service name is a global DNS label, so a name already held by
	// another live service (in any subscription or group) is ErrNameNotAvailable
	// and one held by a soft-deleted service is ErrSoftDeleted, unless the request
	// sets properties.restore to recover it. Location is immutable: a replace that
	// names another location is ErrLocationMismatch. createdAtUtc is minted once;
	// the etag changes on every write. It returns the stored service and whether it
	// was newly created.
	CreateOrUpdateService(
		ctx context.Context, sub, rg, name, location string, in *ServiceInput,
	) (Service, bool, error)
	// UpdateService applies an ARM PATCH: tags and zones are replaced wholesale
	// when supplied, sku/identity are re-resolved only when supplied, and the
	// properties block is merged key-by-key onto the stored block. The merged
	// result is re-validated, so a PATCH cannot blank the publisher fields or leave
	// an invalid SKU/capacity/zones combination. A PATCH on a missing service is a
	// NotFound.
	UpdateService(ctx context.Context, sub, rg, name string, in *ServiceInput) (Service, error)
	// GetService returns the service, or a NotFound error.
	GetService(ctx context.Context, sub, rg, name string) (Service, error)
	// DeleteServiceIfMatch soft-deletes the service, as Azure does for every delete
	// since API version 2020-06-01-preview: the service leaves the live store and is
	// kept, with its child resources, under
	// locations/{location}/deletedservices/{name} until it is purged, recovered or
	// its 48-hour retention lapses. It reports whether the service existed; a
	// non-wildcard ifMatch that does not equal the stored etag is a
	// FailedPrecondition.
	DeleteServiceIfMatch(ctx context.Context, sub, rg, name, ifMatch string) (bool, error)
	// ListServicesByResourceGroup returns every service in the group, sorted by
	// name.
	ListServicesByResourceGroup(ctx context.Context, sub, rg string) ([]Service, error)
	// ListServicesBySubscription returns every service in the subscription, sorted
	// by name.
	ListServicesBySubscription(ctx context.Context, sub string) ([]Service, error)
	// CheckNameAvailability reports whether name can be used for a new service. The
	// name is a global DNS label, so any live or soft-deleted service holding it,
	// in any subscription, makes it unavailable.
	CheckNameAvailability(ctx context.Context, name string) NameAvailability
}

// ManagedIdentity is a service's top-level managed identity. For a
// system-assigned identity the PrincipalID/TenantID are synthesized once (as
// Azure mints them on assignment) and stay stable; UserAssignedIDs holds the
// assigned user-identity resource ids.
type ManagedIdentity struct {
	Type            string   `json:"type"`
	PrincipalID     string   `json:"principalId,omitempty"`
	TenantID        string   `json:"tenantId,omitempty"`
	UserAssignedIDs []string `json:"userAssignedIds,omitempty"`
}

// Service is a stored Microsoft.ApiManagement/service resource. Subscription,
// ResourceGroup and Name preserve the caller's casing. Properties is the full
// properties block as Azure returns it: the caller's writable properties,
// Azure's defaults for the unset ones and the computed read-only fields.
type Service struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Zones         []string          `json:"zones,omitempty"`

	SkuName     string           `json:"skuName"`
	SkuCapacity int32            `json:"skuCapacity"`
	Identity    *ManagedIdentity `json:"identity,omitempty"`

	Properties json.RawMessage `json:"properties,omitempty"`

	// Computed fields. Etag changes on every write; the rest are stable.
	ProvisioningState string    `json:"provisioningState"`
	Etag              string    `json:"etag"`
	CreatedAt         time.Time `json:"createdAt"`
}

// ARMID returns the fully-qualified ARM resource id of the service.
func (s *Service) ARMID() string {
	return idgen.AzureID(s.Subscription, s.ResourceGroup, ProviderNamespace, ServiceType, s.Name)
}

// Endpoints are the host URLs Azure derives from a service name.
type Endpoints struct {
	Gateway         string // https://<name>.azure-api.net (the proxy)
	Portal          string // legacy publisher portal
	DeveloperPortal string // developer portal
	ManagementAPI   string // direct management REST endpoint
	Scm             string // git configuration (SCM) endpoint
}

// Endpoints returns the service's endpoint URLs.
func (s *Service) Endpoints() Endpoints {
	return Endpoints{
		Gateway:         s.endpoint(""),
		Portal:          s.endpoint(".portal"),
		DeveloperPortal: s.endpoint(".developer"),
		ManagementAPI:   s.endpoint(".management"),
		Scm:             s.endpoint(".scm"),
	}
}

// endpoint renders https://<name><infix>.azure-api.net. Azure host names are
// lowercase whatever casing the caller used for the service name.
func (s *Service) endpoint(infix string) string {
	return "https://" + strings.ToLower(s.Name) + infix + HostSuffix
}

// ServiceInput carries the mutable fields of a service create/update request.
// A nil pointer/map/slice means "not supplied": on a PATCH the stored value is
// preserved, so the request overlays only what it names. IfMatch, when set to
// anything but "*", makes the write conditional on the stored etag.
type ServiceInput struct {
	Tags        map[string]string
	Zones       []string
	SkuName     *string
	SkuCapacity *int32
	Identity    *ManagedIdentity
	Properties  json.RawMessage
	IfMatch     string
}

// NameAvailability is the checkNameAvailability verdict.
type NameAvailability struct {
	Available bool
	Reason    string // "Valid", "Invalid" or "AlreadyExists"
	Message   string
}

// RegionalGatewayURL renders the primary region's gateway endpoint,
// https://<name>-<region>-01.regional.azure-api.net.
func (s *Service) RegionalGatewayURL() string {
	return "https://" + strings.ToLower(s.Name) + "-" + NormalizeLocation(s.Location) + "-01.regional.azure-api.net"
}

// NormalizeLocation folds an ARM location display name ("East US") to its
// programmatic form ("eastus"), the form ARM compares locations in.
func NormalizeLocation(loc string) string {
	return strings.ToLower(strings.ReplaceAll(loc, " ", ""))
}
