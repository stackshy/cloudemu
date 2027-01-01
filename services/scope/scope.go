// Package scope identifies the cloud-side container a resource lives in:
// the Azure subscription/resource group, the GCP project, or the OCI
// compartment. Drivers record a resource's scope at create time and filter
// lists by it, so scoped list endpoints (ListByResourceGroup, per-project
// lists, compartmentId queries) return only what the caller's scope actually
// contains.
//
// Request is the one carrier of what a call addressed (container, account,
// region, project, cluster) on the request context; Key and Split shape the
// keys of project-scoped stores.
package scope

import "strings"

// Scope locates a resource. The zero value means "unscoped": AWS resources
// and portable-API callers that don't care about scoping use it, and it
// matches every filter.
type Scope struct {
	Subscription  string
	ResourceGroup string
	Project       string
	// Compartment is the OCI compartment OCID. Matching is exact: real OCI
	// only descends the compartment tree when compartmentIdInSubtree is set.
	Compartment string
}

// IsZero reports whether no scope information is set.
func (s Scope) IsZero() bool {
	return s == Scope{}
}

// Matches reports whether a resource created in scope s is visible under
// filter f. Empty filter fields match anything, so a zero filter lists
// everything and a subscription-only filter spans its resource groups.
// Resources created without scope (portable API) are visible everywhere;
// hiding them from scoped lists would make them unreachable over the wire.
func (s Scope) Matches(f Scope) bool {
	if s.IsZero() {
		return true
	}
	if f.Subscription != "" && s.Subscription != f.Subscription {
		return false
	}
	if f.ResourceGroup != "" && s.ResourceGroup != f.ResourceGroup {
		return false
	}
	if f.Project != "" && s.Project != f.Project {
		return false
	}
	if f.Compartment != "" && s.Compartment != f.Compartment {
		return false
	}
	return true
}

// InResourceGroup reports whether a resource created in scope s belongs to the
// Azure resource group resourceGroup in subscription. Unlike Matches it never
// treats the zero scope as a wildcard, so an unscoped (portable API) resource
// is never selected for a resource-group delete. Names compare
// case-insensitively, as ARM does. An empty subscription on either side
// matches any subscription: the emulator serves a single estate.
func (s Scope) InResourceGroup(subscription, resourceGroup string) bool {
	if s.ResourceGroup == "" || !strings.EqualFold(s.ResourceGroup, resourceGroup) {
		return false
	}

	return s.Subscription == "" || subscription == "" || strings.EqualFold(s.Subscription, subscription)
}

// IDInResourceGroup reports whether the ARM resource id or scope string id is
// the resource group resourceGroup of subscription, or lies under it. Leading
// and trailing slashes are ignored and segments compare case-insensitively.
// The match stops at a segment boundary, so rg1 never selects rg10.
func IDInResourceGroup(id, subscription, resourceGroup string) bool {
	if subscription == "" || resourceGroup == "" {
		return false
	}

	got := strings.ToLower(strings.Trim(id, "/"))
	want := strings.ToLower("subscriptions/" + subscription + "/resourcegroups/" + resourceGroup)

	return got == want || strings.HasPrefix(got, want+"/")
}

// IDAtOrBelow reports whether the ARM scope or resource id is ancestor or
// lies under it. Leading and trailing slashes are ignored, the prefix compares
// case-insensitively and stops at a segment boundary. The root "/" contains
// every id.
func IDAtOrBelow(id, ancestor string) bool {
	if strings.Trim(ancestor, "/") == "" {
		return true
	}

	_, ok := MovedID(id, ancestor, ancestor)

	return ok
}

// Move describes one ARM resource moving to another resource group or
// subscription, for re-keying state kept by its id.
type Move struct {
	// ResourceID is the resource's id before the move, in any casing.
	ResourceID string
	// OldRoot is "/subscriptions/{sub}/resourceGroups/{rg}" the resource left.
	OldRoot string
	// NewRoot is the group the resource joined, spelled the way that group
	// spells itself.
	NewRoot string
}

// Apply re-roots id when it is the moved resource or nested under it: only
// the group root changes, so the rest of id keeps its own spelling whatever
// casing the move request used. ok is false for any other id.
func (mv Move) Apply(id string) (string, bool) {
	if _, ok := MovedID(id, mv.ResourceID, mv.ResourceID); !ok {
		return "", false
	}

	return MovedID(id, mv.OldRoot, mv.NewRoot)
}

// MovedID re-roots id from oldRoot onto newRoot, for an ARM resource that moved
// to another resource group or subscription: an id at or under oldRoot gets
// newRoot in place of that prefix and keeps the rest byte for byte. Leading
// and trailing slashes on the roots are ignored, the prefix compares
// case-insensitively and stops at a segment boundary, and id keeps its own
// leading-slash style. ok is false when id is not at or under oldRoot.
func MovedID(id, oldRoot, newRoot string) (string, bool) {
	lead := strings.HasPrefix(id, "/")
	bare := strings.Trim(id, "/")
	oldBare := strings.Trim(oldRoot, "/")

	if oldBare == "" || len(bare) < len(oldBare) || !strings.EqualFold(bare[:len(oldBare)], oldBare) {
		return "", false
	}

	rest := bare[len(oldBare):]
	if rest != "" && !strings.HasPrefix(rest, "/") {
		return "", false
	}

	out := strings.Trim(newRoot, "/") + rest
	if lead {
		out = "/" + out
	}

	return out, true
}
