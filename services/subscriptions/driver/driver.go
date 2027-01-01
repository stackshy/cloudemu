// Package driver defines the interface for the Azure subscriptions a caller can
// reach and the tenant they are in (Microsoft.Resources subscriptions and
// tenants).
package driver

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// ReasonNotFound is the reason ARM refuses a request in a subscription that
// does not exist with.
const ReasonNotFound = "SubscriptionNotFound"

// StateEnabled is the state of a subscription that takes requests.
const StateEnabled = "Enabled"

// Subscription is one Azure subscription.
type Subscription struct {
	ID          string            `json:"id"`
	DisplayName string            `json:"displayName"`
	State       string            `json:"state"`
	TenantID    string            `json:"tenantId"`
	Tags        map[string]string `json:"tags,omitempty"`
}

// Tenant is a Microsoft Entra tenant.
type Tenant struct {
	ID            string
	DisplayName   string
	Category      string
	CountryCode   string
	DefaultDomain string
	Domains       []string
	Type          string
}

// Subscriptions is the subscriptions and tenants API. Subscription ids match in
// any casing.
//
//cloudemu:primary
type Subscriptions interface {
	// CreateSubscription adds an enabled subscription, or fails with
	// AlreadyExists.
	CreateSubscription(ctx context.Context, id string) (*Subscription, error)
	// GetSubscription returns NotFound with ReasonNotFound for a subscription
	// that does not exist.
	GetSubscription(ctx context.Context, id string) (*Subscription, error)
	// ListSubscriptions lists the configured subscriptions in their order, then
	// the others by id.
	ListSubscriptions(ctx context.Context) ([]Subscription, error)
	ListTenants(ctx context.Context) ([]Tenant, error)
}

// Directory is what the server reads on every request in a subscription.
type Directory interface {
	// State reports the state of the subscription s names, and false when it
	// does not exist.
	State(ctx context.Context, s scope.Scope) (scope.State, bool)
}

// NotFound is the error of a request in a subscription that does not exist.
func NotFound(id string) error {
	return cerrors.NewReasonf(cerrors.NotFound, ReasonNotFound, "The subscription '%s' could not be found.", id)
}
