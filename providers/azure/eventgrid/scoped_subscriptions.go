package eventgrid

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ scope.ExtensionMember = (*Mock)(nil)

// scopedKey is the key of an extension event subscription and the name of its
// delivery rule. Several scopes can share a delivery bus, so it holds the scope.
func scopedKey(scopeID, name string) string {
	return strings.ToLower(strings.TrimRight(scopeID, "/") + "/" + name)
}

// PutScopedSubscription creates or replaces an event subscription.
func (m *Mock) PutScopedSubscription(
	ctx context.Context, scopeID string, sub driver.EventGridSubscription,
) (*driver.EventGridScopedSubscription, error) {
	if scopeID == "" || sub.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "event subscription scope and name are required")
	}

	out := driver.EventGridScopedSubscription{Scope: scopeID, Name: sub.Name, Properties: slices.Clone(sub.Properties)}

	m.resourceMu.Lock()
	m.storeScoped(&out)
	m.resourceMu.Unlock()

	m.validateSubscription(ctx, out.Name, out.Scope, string(out.Properties))

	out = out.Clone()

	return &out, nil
}

// patchScoped merges patch into the event subscription at key and stores it.
func (m *Mock) patchScoped(key string, patch json.RawMessage) (driver.EventGridScopedSubscription, error) {
	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	sub, ok := m.scopedSubs.Get(key)
	if !ok {
		return sub, errSubscriptionNotFound()
	}

	sub.Properties = slices.Clone(driver.MergeEventGridProperties(sub.Properties, patch))
	m.storeScoped(&sub)

	return sub, nil
}

// storeScoped saves sub with its delivery rule. The caller holds resourceMu.
func (m *Mock) storeScoped(sub *driver.EventGridScopedSubscription) {
	key, bus := scopedKey(sub.Scope, sub.Name), deliveryBusName(sub.Scope)

	// A scope spelled in another casing is the same event subscription but can
	// name another delivery bus.
	if old, ok := m.scopedSubs.Get(key); ok && deliveryBusName(old.Scope) != bus {
		m.deleteDeliveryRule(deliveryBusName(old.Scope), key)
	}

	m.scopedSubs.Set(key, *sub)
	m.putDeliveryRule(bus, key, string(sub.Properties))
}

// dropScoped deletes the event subscription at key with its delivery rule. The
// caller holds resourceMu.
func (m *Mock) dropScoped(key string) bool {
	sub, ok := m.scopedSubs.Get(key)
	if !ok {
		return false
	}

	m.scopedSubs.Delete(key)
	m.deleteDeliveryRule(deliveryBusName(sub.Scope), key)

	return true
}

// UpdateScopedSubscription merges patch into the properties.
func (m *Mock) UpdateScopedSubscription(
	ctx context.Context, scopeID, name string, patch json.RawMessage,
) (*driver.EventGridScopedSubscription, error) {
	sub, err := m.patchScoped(scopedKey(scopeID, name), patch)
	if err != nil {
		return nil, err
	}

	m.validateSubscription(ctx, sub.Name, sub.Scope, string(sub.Properties))

	out := sub.Clone()

	return &out, nil
}

// SubscriptionURL returns the endpoint of a WebHook event subscription.
//
//cloudemu:nointercept reads properties the caller got from an intercepted call
func (*Mock) SubscriptionURL(props json.RawMessage) (string, error) {
	var sub struct {
		Destination struct {
			EndpointType string `json:"endpointType"`
			Properties   struct {
				EndpointURL string `json:"endpointUrl"`
			} `json:"properties"`
		} `json:"destination"`
	}

	if len(props) > 0 {
		_ = json.Unmarshal(props, &sub)
	}

	if !strings.EqualFold(sub.Destination.EndpointType, "WebHook") {
		return "", errors.NewReason(errors.InvalidArgument, reasonBadRequest, "getFullUrl is only supported for WebHook destinations")
	}

	return sub.Destination.Properties.EndpointURL, nil
}

// GetScopedSubscription returns one event subscription.
func (m *Mock) GetScopedSubscription(_ context.Context, scopeID, name string) (*driver.EventGridScopedSubscription, error) {
	sub, ok := m.scopedSubs.Get(scopedKey(scopeID, name))
	if !ok {
		return nil, errSubscriptionNotFound()
	}

	out := sub.Clone()

	return &out, nil
}

// DeleteScopedSubscription deletes an event subscription.
func (m *Mock) DeleteScopedSubscription(ctx context.Context, scopeID, name string) (_ bool, err error) {
	defer m.Extensions().DeletedID(ctx, &err, scopeID+"/providers/Microsoft.EventGrid/eventSubscriptions/"+name)

	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	return m.dropScoped(scopedKey(scopeID, name)), nil
}

// ListScopedSubscriptions returns the event subscriptions of a resource, or of
// a resource group or subscription and the resource groups in it, ordered by
// name.
func (m *Mock) ListScopedSubscriptions(_ context.Context, scopeID string) ([]driver.EventGridScopedSubscription, error) {
	out := make([]driver.EventGridScopedSubscription, 0)

	for _, sub := range m.scopedSubs.All() {
		if listedAt(sub.Scope, scopeID) {
			out = append(out, sub.Clone())
		}
	}

	slices.SortFunc(out, func(a, b driver.EventGridScopedSubscription) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Scope, b.Scope))
	})

	return out, nil
}

// listedAt reports whether a list at scopeID returns an event subscription on
// subScope. The lists of a resource group and of a subscription hold only the
// global event subscriptions, not the regional ones of single resources.
func listedAt(subScope, scopeID string) bool {
	if isResourceScope(scopeID) {
		return strings.EqualFold(strings.TrimRight(subScope, "/"), strings.TrimRight(scopeID, "/"))
	}

	return !isResourceScope(subScope) && scope.IDAtOrBelow(subScope, scopeID)
}

// DeleteScopedSubscriptionsUnder deletes the event subscriptions of a deleted
// resource and of everything nested under it.
func (m *Mock) DeleteScopedSubscriptionsUnder(_ context.Context, id string) error {
	if strings.Trim(id, "/") == "" {
		return errors.New(errors.InvalidArgument, "resource id is required")
	}

	m.dropScopedWhere(func(scopeID string) bool { return scope.IDAtOrBelow(scopeID, id) })

	return nil
}

func (m *Mock) dropScopedWhere(match func(scopeID string) bool) {
	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	for key, sub := range m.scopedSubs.All() {
		if match(sub.Scope) {
			m.dropScoped(key)
		}
	}
}

// PurgeTree deletes the event subscriptions on a deleted resource and on what
// is under it, as Azure does.
//
//cloudemu:nointercept part of the delete of a resource, not an event subscription operation
func (m *Mock) PurgeTree(ctx context.Context, armID string) error {
	return m.DeleteScopedSubscriptionsUnder(ctx, armID)
}

// MoveTree moves the event subscriptions of a resource that moved, as Azure does.
//
//cloudemu:nointercept part of a resource move, not an event subscription operation
func (m *Mock) MoveTree(ctx context.Context, mv scope.Move) error {
	return m.MoveScopedSubscriptions(ctx, mv)
}

// MoveScopedSubscriptions moves the event subscriptions of a resource that
// moved to another resource group, and of everything nested under it. One on a
// subscription or resource group never matches: only a resource moves.
func (m *Mock) MoveScopedSubscriptions(_ context.Context, mv scope.Move) error {
	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	for key, sub := range m.scopedSubs.All() {
		to, ok := mv.Apply(sub.Scope)
		if !ok || to == sub.Scope {
			continue
		}

		m.dropScoped(key)

		sub.Scope = to
		m.storeScoped(&sub)
	}

	return nil
}
