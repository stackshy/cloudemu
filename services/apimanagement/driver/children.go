package driver

import (
	"encoding/json"
	"errors"
)

// Portal setting names (…/portalsettings/{name}).
const (
	PortalSignIn     = "signin"
	PortalSignUp     = "signup"
	PortalDelegation = "delegation"
)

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
