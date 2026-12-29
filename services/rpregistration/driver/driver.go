// Package driver defines the interface for the resource provider registrations
// of an Azure subscription (Microsoft.Resources providers).
package driver

import "context"

// Registration states: NotRegistered for a namespace never registered,
// Unregistered once a registration has been removed.
const (
	StateRegistered    = "Registered"
	StateNotRegistered = "NotRegistered"
	StateUnregistered  = "Unregistered"
)

// Registration is the state of one namespace in one subscription. Explicit
// marks a state a caller set with register or unregister, as opposed to a
// namespace registered on first use.
type Registration struct {
	Subscription string `json:"subscription"`
	Namespace    string `json:"namespace"`
	State        string `json:"state"`
	Explicit     bool   `json:"explicit,omitempty"`
}

// Registrations is the provider registration API. Subscriptions and namespaces
// match in any casing.
//
//cloudemu:primary
type Registrations interface {
	RegisterProvider(ctx context.Context, subscription, namespace string) (*Registration, error)
	// UnregisterProvider refuses with FailedPrecondition when inUse says that the
	// subscription still has resources of the namespace.
	UnregisterProvider(ctx context.Context, subscription, namespace string, inUse bool) (*Registration, error)
	// GetRegistration returns NotFound for a namespace whose state never changed
	// in the subscription.
	GetRegistration(ctx context.Context, subscription, namespace string) (*Registration, error)
	// ListRegistrations lists the namespaces whose state changed in the
	// subscription, ordered by namespace.
	ListRegistrations(ctx context.Context, subscription string) ([]Registration, error)
}

// Admission is what the server asks on requests that are no registration
// operation. It takes no context: a fault on the registration operations must
// not reach those requests.
type Admission interface {
	// AdmitWrite decides whether a create, update or action may run in a
	// namespace whose initial state is initial, and registers it on first use.
	AdmitWrite(subscription, namespace, initial string) error
	// RegisterForDeployment registers a namespace a template deployment uses.
	RegisterForDeployment(subscription, namespace string)
}

// Provider is a resource provider Azure publishes, and the state a
// subscription starts with.
type Provider struct {
	Namespace     string
	State         string
	ResourceTypes []ResourceType
}

// ResourceType is one type of a resource provider. Name is relative to the
// namespace, "servers/databases"; the newest api-version comes first.
type ResourceType struct {
	Name        string
	Locations   []string
	APIVersions []string
}

// Reasons CheckAPIVersion refuses a request for. Each is the ARM code itself.
const (
	ReasonInvalidNamespace     = "InvalidResourceNamespace"
	ReasonInvalidResourceType  = "InvalidResourceType"
	ReasonNoRegisteredProvider = "NoRegisteredProviderFound"
)

// Catalog is what Azure publishes about its resource providers: their types
// and the api-versions of each. It is the same for every subscription.
// Namespaces and types match in any casing.
type Catalog interface {
	// ListProviders returns every resource provider, ordered by namespace.
	ListProviders() []Provider
	// GetProvider returns one resource provider, false when Azure has none of
	// that name.
	GetProvider(namespace string) (*Provider, bool)
	// CheckNamespace refuses a namespace Azure does not have with
	// ReasonInvalidNamespace.
	CheckNamespace(namespace string) error
	// InitialState returns the spelling Azure uses for a namespace and the state
	// a subscription starts with, false when Azure has none of that name.
	InitialState(namespace string) (name, state string, ok bool)
	// CheckAPIVersion refuses a request for a type with an api-version Azure
	// does not have. A nested type that is not in the catalog has the versions
	// of its parent, and a version newer than the newest known one passes.
	CheckAPIVersion(namespace, resourceType, version string) error
	// LatestAPIVersion returns the newest stable api-version of a full type,
	// "Microsoft.Storage/storageAccounts", "" when it is unknown.
	LatestAPIVersion(resourceType string) string
}
