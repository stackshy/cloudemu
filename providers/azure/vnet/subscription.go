package vnet

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// subOf returns the subscription of the call about the record local of store,
// see scope.SubscriptionHolding.
func (m *Mock) subOf(ctx context.Context, store interface{ Keys() []string }, local string) string {
	return scope.SubscriptionHolding(ctx, store, m.opts.AccountID, local)
}

// groupKey is the part of a store key after the subscription. Resource-group
// names are case-insensitive in Azure; the resource name is kept as is.
func groupKey(resourceGroup, name string) string {
	return strings.ToLower(resourceGroup) + "/" + name
}

// endpointKey is the store key of the private endpoint the call is about.
func (m *Mock) endpointKey(ctx context.Context, resourceGroup, name string) string {
	return privateLinkKey(m.subOf(ctx, m.azurePrivateEndpoints, groupKey(resourceGroup, name)), resourceGroup, name)
}

// newSub is the subscription a new resource belongs to.
func (m *Mock) newSub(ctx context.Context) string {
	return scope.SubscriptionOr(ctx, m.opts.AccountID)
}

// reaches reports whether an id naming subscription named reaches a record of
// subscription have, see scope.Reaches.
func (m *Mock) reaches(named, have string) bool {
	return scope.Reaches(named, have, m.opts.AccountID, m.opts.AzureSubscriptions)
}

// refCtx scopes ctx to the subscription an ARM id names.
func (m *Mock) refCtx(ctx context.Context, ref *driver.AzureResourceID) context.Context {
	if !scope.Known(ref.Subscription, m.opts.AccountID, m.opts.AzureSubscriptions) {
		return ctx
	}

	return scope.WithSubscription(ctx, ref.Subscription)
}

// anySubscription is ctx naming no subscription, for a look across all.
func anySubscription(ctx context.Context) context.Context {
	req, _ := scope.FromContext(ctx)
	req.Scope.Subscription = ""

	return scope.WithRequest(ctx, req)
}

// describeScoped is describeResources with the full list limited to the
// subscription of the call.
func describeScoped[T, R any](
	ctx context.Context, store *memstore.Store[*T], ids []string, sub func(*T) string, toInfo func(*T) R,
) []R {
	if len(ids) > 0 {
		return describeResources(store, ids, toInfo)
	}

	out := make([]R, 0)

	for _, v := range store.SortedValues() {
		if scope.Lists(ctx, sub(v)) {
			out = append(out, toInfo(v))
		}
	}

	return out
}
