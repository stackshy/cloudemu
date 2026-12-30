package driver

import (
	"context"
	"encoding/json"
)

// FunctionApps is an optional capability: the Azure state of a function app
// that FunctionInfo has no field for: its region and plan, app settings,
// config documents, publishing policies, keys and deployed functions.
// providers/azure/functions implements it.
type FunctionApps interface {
	// UpsertSiteMeta creates the metadata of a site or replaces its settable part.
	// The generated keys and the deployed functions stay.
	UpsertSiteMeta(ctx context.Context, in SiteMeta) (*SiteMeta, error)
	// SiteNameOwnedElsewhere reports whether another resource group has a site of this name.
	SiteNameOwnedElsewhere(ctx context.Context, subscription, resourceGroup, name string) bool
	// CheckSiteOwner refuses the name, with ReasonConflict, when a site of
	// another resource group has it.
	CheckSiteOwner(ctx context.Context, subscription, resourceGroup, name string) error
	// PatchSiteMeta changes only the fields the patch sets.
	PatchSiteMeta(ctx context.Context, subscription, resourceGroup, name string, patch SiteMetaPatch) (*SiteMeta, error)
	// SetSiteState sets the running state of a site.
	SetSiteState(ctx context.Context, subscription, resourceGroup, name, state string) (*SiteMeta, error)
	// GetSiteMeta returns the metadata of a site, or NotFound.
	GetSiteMeta(ctx context.Context, subscription, resourceGroup, name string) (*SiteMeta, error)
	// DeleteSiteMeta deletes the metadata of a site. A missing site is no error.
	DeleteSiteMeta(ctx context.Context, subscription, resourceGroup, name string) error
	// ListSiteMeta returns a resource group's sites, or a subscription's when resourceGroup is empty.
	ListSiteMeta(ctx context.Context, subscription, resourceGroup string) ([]SiteMeta, error)
	// CreateSiteFunction adds a function to a site or replaces it.
	// It reports whether the function is new.
	CreateSiteFunction(ctx context.Context, site string, fn SiteFunction) (*SiteFunction, bool, error)
	// GetSiteFunction returns one function of a site, or NotFound.
	GetSiteFunction(ctx context.Context, site, name string) (*SiteFunction, error)
	// ListSiteFunctions returns the functions of a site, ordered by name.
	ListSiteFunctions(ctx context.Context, site string) ([]SiteFunction, error)
	// DeleteSiteFunction removes a function from a site.
	DeleteSiteFunction(ctx context.Context, site, name string) error
	// FunctionKeys returns the keys of one function of a site.
	FunctionKeys(ctx context.Context, site, name string) (map[string]string, error)
	// UpdateAppSettings replaces the app settings of a site and nothing else.
	UpdateAppSettings(ctx context.Context, subscription, resourceGroup, name string, settings map[string]string) (*SiteMeta, error)
	// SetSiteConfigBlob replaces one config/{kind} document of a site. A nil raw removes it.
	// Writing authsettingsv2 makes authsettings report version v2.
	SetSiteConfigBlob(ctx context.Context, subscription, resourceGroup, name, kind string, raw json.RawMessage) (*SiteMeta, error)
	// SiteConfigDocument returns one config/{kind} document of a site, or its
	// default. A backup document is NotFound until it is written.
	SiteConfigDocument(ctx context.Context, subscription, resourceGroup, name, kind string) (json.RawMessage, error)
	// SetPublishingPolicy allows or refuses basic-auth publishing on "ftp" or "scm".
	SetPublishingPolicy(ctx context.Context, subscription, resourceGroup, name, kind string, allow bool) (*SiteMeta, error)
	// IsSiteNameTaken reports whether any site uses the name.
	IsSiteNameTaken(ctx context.Context, name string) bool
	// CheckSiteName refuses an empty name with ReasonBadRequest.
	CheckSiteName(name string) error
}

// The reasons of refusing a function app call.
const (
	ReasonConflict   = "Conflict"
	ReasonBadRequest = "BadRequest"
	ReasonNotFound   = "NotFound"
)

// ScopedFunctionApps is an optional capability: a function app read or deleted
// only in the resource group it belongs to. Functions are keyed by name across
// resource groups, because Azure site names are global, so without the scope a
// call for the wrong resource group would reach another group's site.
// providers/azure/functions implements it.
type ScopedFunctionApps interface {
	// GetFunctionScoped returns the function, or NotFound when it is in another resource group.
	GetFunctionScoped(ctx context.Context, subscription, resourceGroup, name string) (*FunctionInfo, error)
	// DeleteFunctionScoped deletes the function and its site metadata, or returns NotFound.
	DeleteFunctionScoped(ctx context.Context, subscription, resourceGroup, name string) error
}

// SiteIdentity is the managed-service-identity attached to a function app
// (Microsoft.Web/sites identity envelope). For a system-assigned identity the
// PrincipalID/TenantID are synthesized on store; for each user-assigned
// identity the per-identity PrincipalID/ClientID are synthesized. On input only
// Type and the UserAssigned keys (the identities to attach) are meaningful.
type SiteIdentity struct {
	Type         string
	PrincipalID  string
	TenantID     string
	UserAssigned map[string]UserAssignedIdentity
}

// UserAssignedIdentity is one entry of SiteIdentity.UserAssigned: the
// synthesized principal/client id pair Azure reports for an attached
// user-assigned identity.
type UserAssignedIdentity struct {
	PrincipalID string
	ClientID    string
}

// SiteFunction is one function deployed to a function app
// (Microsoft.Web/sites/functions). Azure discovers these from the deployed
// code; here they are created explicitly via the ARM CreateFunction PUT.
type SiteFunction struct {
	Name       string
	Config     map[string]any //clonegen:tree
	Language   string
	IsDisabled bool
	Keys       map[string]string
}

// SiteMeta holds the Azure-specific state of a function app that the portable
// serverless FunctionInfo does not model: the region it was created in, its
// plan/HTTPS flags, the app settings (with values), and the host/function keys.
// It is stored alongside the portable function so a Microsoft.Web/sites request
// can reconstruct the full ARM site resource.
type SiteMeta struct {
	Name           string
	Subscription   string
	ResourceGroup  string
	Location       string
	Kind           string
	ServerFarmID   string
	HTTPSOnly      bool
	Reserved       bool
	LinuxFxVersion string
	// AlwaysOn is the site_config always_on flag. It is a *bool so an explicit
	// false round-trips distinctly from "never set" (nil), matching real Azure
	// and Terraform's azurerm_linux_web_app.
	AlwaysOn *bool
	// FtpsState and MinTLSVersion are site_config knobs real Azure returns from
	// GetConfiguration (config/web); stored here so they survive a round-trip.
	FtpsState         string
	MinTLSVersion     string
	ProvisioningState string
	// State is the running state reported on the ARM site ("Running" on create,
	// "Stopped" after a stop). Start/stop toggle it; a plain update leaves it.
	State string
	// Identity is the resolved managed-service-identity, nil when the site has
	// none attached. It is resolved (synthesized) on upsert.
	Identity         *SiteIdentity
	AppSettings      map[string]string
	MasterKey        string
	HostFunctionKeys map[string]string
	SystemKeys       map[string]string
	Functions        map[string]*SiteFunction
	// SiteConfig is the raw properties.siteConfig of the last site PUT or
	// config/web write. GET config/web overlays it on the service defaults.
	SiteConfig json.RawMessage
	// Configs holds the other config/{name} documents (connectionstrings,
	// logs, authsettingsv2, ...) keyed by lowercase name, each the raw
	// properties object last written.
	Configs map[string]json.RawMessage
	// PublishingPolicies maps "ftp"/"scm" to the basic-auth allow flag. A
	// missing entry means allowed, the Azure default.
	PublishingPolicies map[string]bool
	// PublishingPassword is minted once at create and returned by
	// config/publishingcredentials/list.
	PublishingPassword string
}

// SiteMetaPatch carries only the fields a PATCH (WebApps_Update) request
// supplied. A nil field is left as stored. This is what distinguishes PATCH's
// partial-update semantics from PUT's full replace: real Azure preserves any
// property the PATCH body omits.
type SiteMetaPatch struct {
	Location       *string
	Kind           *string
	ServerFarmID   *string
	HTTPSOnly      *bool
	Reserved       *bool
	LinuxFxVersion *string
	// AlwaysOn/FtpsState/MinTLSVersion, when non-nil, replace the stored value;
	// nil preserves it (PATCH partial-update semantics).
	AlwaysOn      *bool
	FtpsState     *string
	MinTLSVersion *string
	// Identity, when non-nil, replaces the attached identity (a Type of "None"
	// detaches it, matching `az functionapp identity remove`); nil preserves the
	// current identity.
	Identity *SiteIdentity
	// AppSettings, when non-nil, replaces the stored settings; nil preserves them.
	AppSettings *map[string]string
}
