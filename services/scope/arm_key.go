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

// AllSubscriptions is ctx naming no subscription, for a look across all of them.
func AllSubscriptions(ctx context.Context) context.Context {
	req, _ := FromContext(ctx)
	req.Scope.Subscription = ""

	return WithRequest(ctx, req)
}

// Lists reports whether a list covers a record of subscription: a call that
// names a subscription lists only its records.
func Lists(ctx context.Context, subscription string) bool {
	want := SubscriptionOr(ctx, "")

	return want == "" || strings.EqualFold(subscription, want)
}

// Reaches reports whether an ARM id naming subscription named reaches a record
// of subscription have. An id naming a subscription that does not exist, as a
// Go caller may write, reaches the records of fallback.
func Reaches(named, have, fallback string, exists func(subscription string) bool) bool {
	if named == "" || strings.EqualFold(named, have) {
		return true
	}

	return strings.EqualFold(have, fallback) && !exists(named)
}

// Means returns the subscription that an ARM id naming subscription named means
// in a resource of subscription from: the one it names when that is from or
// exists, else fallback. An id that names none means from.
func Means(named, from, fallback string, exists func(subscription string) bool) string {
	if named == "" {
		return from
	}

	if strings.EqualFold(named, from) || exists(named) {
		return named
	}

	return fallback
}

// Covering is ctx for a call about all that in covers. Without a subscription
// that is every one, also when ctx names one.
func Covering(ctx context.Context, in Scope) context.Context {
	return WithSubscription(AllSubscriptions(ctx), in.Subscription)
}

// OneOf answers which subscriptions exist for a service that is not wired to
// the store of them: those of the configuration.
func OneOf(fallback string, others []string) func(subscription string) bool {
	return func(named string) bool {
		return strings.EqualFold(named, fallback) ||
			slices.ContainsFunc(others, func(o string) bool { return strings.EqualFold(o, named) })
	}
}
