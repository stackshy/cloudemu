package driver

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// EventGridScopedSubscriptions manages Azure event subscriptions created as an
// extension of a subscription, a resource group or any resource but an Event
// Grid topic, whose subscriptions are rules of the portable driver. They are
// consumed through an optional interface.
//
// A scope is a full ARM id. A read or an update of an absent event
// subscription returns NotFound. A delete reports whether it existed.
type EventGridScopedSubscriptions interface {
	// PutScopedSubscription creates or replaces an event subscription.
	PutScopedSubscription(ctx context.Context, scopeID string, sub EventGridSubscription) (*EventGridScopedSubscription, error)
	// UpdateScopedSubscription merges patch into the properties.
	UpdateScopedSubscription(ctx context.Context, scopeID, name string, patch json.RawMessage) (*EventGridScopedSubscription, error)
	// GetScopedSubscription returns one event subscription.
	GetScopedSubscription(ctx context.Context, scopeID, name string) (*EventGridScopedSubscription, error)
	// SubscriptionURL returns the endpoint in the properties of an event
	// subscription, of any kind of scope. Only a WebHook has one.
	SubscriptionURL(props json.RawMessage) (string, error)
	// DeleteScopedSubscription deletes an event subscription.
	DeleteScopedSubscription(ctx context.Context, scopeID, name string) (existed bool, err error)
	// ListScopedSubscriptions returns the event subscriptions of a resource. For
	// a resource group or subscription it returns those of that scope and of the
	// resource groups in it, but not those of single resources. Ordered by name.
	ListScopedSubscriptions(ctx context.Context, scopeID string) ([]EventGridScopedSubscription, error)
	// DeleteScopedSubscriptionsUnder deletes the event subscriptions of a deleted
	// resource and of everything nested under it.
	DeleteScopedSubscriptionsUnder(ctx context.Context, id string) error
	// MoveScopedSubscriptions moves the event subscriptions of a resource that
	// moved to another resource group, and of everything nested under it.
	MoveScopedSubscriptions(ctx context.Context, mv scope.Move) error
}

// EventGridScopedSubscription is an event subscription on an ARM scope.
type EventGridScopedSubscription struct {
	Scope      string          `json:"scope"`
	Name       string          `json:"name"`
	Properties json.RawMessage `json:"properties,omitempty"`
}

// MergeEventGridProperties returns the ARM properties of an event subscription
// after an update: a top-level key of patch replaces the stored one, and a key
// patch leaves out stays.
func MergeEventGridProperties(existing, patch json.RawMessage) json.RawMessage {
	if len(patch) == 0 {
		return existing
	}

	base := map[string]json.RawMessage{}
	if len(existing) > 0 {
		_ = json.Unmarshal(existing, &base)
	}

	over := map[string]json.RawMessage{}
	if err := json.Unmarshal(patch, &over); err != nil {
		return existing
	}

	for k, v := range over {
		base[k] = v
	}

	out, err := json.Marshal(base)
	if err != nil {
		return existing
	}

	return out
}
