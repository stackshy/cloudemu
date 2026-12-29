package driver

import (
	"context"
	"encoding/json"
	"errors"
)

// Portal setting names (…/portalsettings/{name}).
const (
	PortalSignIn     = "signin"
	PortalSignUp     = "signup"
	PortalDelegation = "delegation"
)

// ServiceChildren manages what belongs to one service: its child resources,
// its policy, its portal settings and its tenant access.
type ServiceChildren interface {
	// ListResources returns a collection sorted by name, secrets masked.
	ListResources(ctx context.Context, sub, rg, svc, key string) ([]ChildResource, error)
	// GetResource returns one member of a collection, secrets masked.
	GetResource(ctx context.Context, sub, rg, svc, key, name string) (ChildResource, error)
	// PutResource creates or updates one child resource of a service collection
	// (see the Key constants; nested keys read "apis/{id}/operations"). merge is
	// PATCH semantics: the supplied properties are laid over the stored ones. A
	// PUT replaces the writable properties and re-applies Azure's defaults. It
	// reports whether the resource was newly created.
	PutResource(
		ctx context.Context, sub, rg, svc, key, name string, props json.RawMessage, ifMatch string, merge bool,
	) (ChildResource, bool, error)
	// DeleteResource removes one member of a collection (and anything nested under
	// an API or product), reporting whether it existed.
	DeleteResource(ctx context.Context, sub, rg, svc, key, name, ifMatch string) (bool, error)
	// ResourceSecrets returns the unmasked properties of a named value or a
	// subscription (the listValue and listSecrets actions).
	ResourceSecrets(ctx context.Context, sub, rg, svc, key, name string) (json.RawMessage, error)
	// GetPolicy returns the service-level (global) policy, or NotFound when none is
	// set.
	GetPolicy(ctx context.Context, sub, rg, svc string) (ChildResource, error)
	// PutPolicy sets the service-level policy from an inline XML document (format
	// xml or rawxml; the -link formats, which make Azure fetch the document, are
	// not supported). The document must be well-formed XML. It reports whether the
	// policy was newly created.
	PutPolicy(ctx context.Context, sub, rg, svc, value, format, ifMatch string) (ChildResource, bool, error)
	// DeletePolicy removes the service-level policy, reporting whether one was set.
	DeletePolicy(ctx context.Context, sub, rg, svc, ifMatch string) (bool, error)
	// GetPortalSetting returns a developer portal setting (signin, signup or
	// delegation). The delegation validation key is a secret and is left out; read
	// it with DelegationValidationKey.
	GetPortalSetting(ctx context.Context, sub, rg, svc, name string) (ChildResource, error)
	// PutPortalSetting replaces a developer portal setting's properties block.
	PutPortalSetting(
		ctx context.Context, sub, rg, svc, name string, props json.RawMessage, ifMatch string,
	) (ChildResource, error)
	// DelegationValidationKey returns the delegation settings' validation key (the
	// delegation listSecrets action), "" when none is set.
	DelegationValidationKey(ctx context.Context, sub, rg, svc string) (string, error)
	// GetTenantAccess returns a tenant access entity (access or gitAccess),
	// including its keys; the HTTP layer reveals them only from listSecrets.
	GetTenantAccess(ctx context.Context, sub, rg, svc, name string) (TenantAccess, error)
	// UpdateTenantAccess enables or disables a tenant access entity.
	UpdateTenantAccess(
		ctx context.Context, sub, rg, svc, name string, enabled *bool, ifMatch string,
	) (TenantAccess, error)
}

// ChildResource is a stored child resource of a service (an API, a product,
// the service policy or a portal setting): its name, its properties block as
// Azure returns it, and its etag, which changes on every write.
type ChildResource struct {
	Name       string          `json:"name"`
	Properties json.RawMessage `json:"properties"`
	Etag       string          `json:"etag"`
}

// TenantAccess is a tenant access information entity (access or gitAccess):
// whether direct management / git access is enabled, and its principal and
// keys, which only listSecrets reveals.
type TenantAccess struct {
	Name         string `json:"name"`
	Enabled      bool   `json:"enabled"`
	PrincipalID  string `json:"principalId"`
	PrimaryKey   string `json:"primaryKey"`
	SecondaryKey string `json:"secondaryKey"`
	Etag         string `json:"etag"`
}

// Children are the child resources held for one service.
type Children struct {
	APIs     map[string]*ChildResource `json:"apis,omitempty"`
	Products map[string]*ChildResource `json:"products,omitempty"`
	Policy   *ChildResource            `json:"policy,omitempty"`
	Portal   map[string]*ChildResource `json:"portalSettings,omitempty"`
	Tenant   map[string]*TenantAccess  `json:"tenantAccess,omitempty"`

	// Sub holds the other child collections of the service, keyed by their
	// lowercase path under the service: "namedvalues", "backends", "loggers",
	// "subscriptions", and the collections nested under an API or product
	// ("apis/{id}/operations", "apis/{id}/policies", "products/{id}/policies").
	Sub map[string]map[string]*ChildResource `json:"sub,omitempty"`
}

// ErrTierNotSupported reports a child resource that does not exist in the
// service's tier (the developer portal settings and tenant access on
// Consumption and v2).
var ErrTierNotSupported = errors.New("not supported in this API Management tier")
