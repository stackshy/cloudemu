package scope

import (
	"context"
	"slices"
	"strings"
)

// ARMKey is the store key of an Azure resource. A resource group belongs to one
// subscription, so the same group and name in two of them are two resources.
// local names the resource inside its subscription.
func ARMKey(subscription, local string) string {
	return strings.ToLower(subscription) + "/" + local
}

// SubscriptionHolding returns the subscription that a call about local means, where store is
// keyed by ARMKey. It is the subscription of the call. A call that names none
// means fallback, or else the first subscription in key order that holds local.
func SubscriptionHolding(ctx context.Context, store interface{ Keys() []string }, fallback, local string) string {
	if sub := SubscriptionOr(ctx, ""); sub != "" {
		return sub
	}

	keys := store.Keys()
	if slices.Contains(keys, ARMKey(fallback, local)) {
		return fallback
	}

	slices.Sort(keys)

	for _, key := range keys {
		if sub, rest, ok := Split(key); ok && rest == local {
			return sub
		}
	}

	return fallback
}

// Lists reports whether a list covers a record of subscription: a call that
// names a subscription lists only its records.
func Lists(ctx context.Context, subscription string) bool {
	want := SubscriptionOr(ctx, "")

	return want == "" || strings.EqualFold(subscription, want)
}
