package azure

import (
	"net/http"
	"strings"
)

// The verbs that end an ARM operation name.
const (
	verbRead   = "read"
	verbWrite  = "write"
	verbDelete = "delete"
	verbAction = "action"
)

const (
	providerResources = "Microsoft.Resources"
	// groupType is the type path of a resource group in operation names.
	groupType = "subscriptions/resourceGroups"
	pairLen   = 2 // a type and a name, or "providers" and a namespace
)

// armTarget is the resource an ARM request acts on, read from its path.
type armTarget struct {
	Subscription  string
	ResourceGroup string
	// Provider and Types name the innermost resource type of the path, so an
	// extension resource such as a lock has its own type and not that of the
	// resource it is on. Types ends with the action of a POST. Both are empty
	// for a path that names no resource.
	Provider, Types string
	// ResourceID is the path without the action of a POST.
	ResourceID string
}

// parseTarget reads the target of an ARM request. ok is false for a path that
// is not under a subscription.
func parseTarget(method, urlPath string) (t armTarget, ok bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) < pairLen || !strings.EqualFold(parts[0], "subscriptions") || parts[1] == "" {
		return armTarget{}, false
	}

	t.Subscription = parts[1]
	rest := parts[pairLen:]

	if len(rest) >= pairLen && strings.EqualFold(rest[0], "resourceGroups") {
		t.ResourceGroup = rest[1]
		rest = rest[pairLen:]
	}

	// A path that ends with a type and no name ends with the action of a POST.
	action := method == http.MethodPost && len(parts)%pairLen != 0
	if action {
		parts = parts[:len(parts)-1]
	}

	t.ResourceID = "/" + strings.Join(parts, "/")
	t.setType(rest, action)

	return t, true
}

// setType fills the provider and types of t from the segments of its path
// after the resource group. Without a provider they name the group itself, or
// an action on it, and nothing for any other path.
func (t *armTarget) setType(segs []string, action bool) {
	provider, types := innermostType(segs)

	if provider == "" {
		if t.ResourceGroup == "" || len(types) > 1 || (len(types) == 1 && !action) {
			return
		}

		provider, types = providerResources, append([]string{groupType}, types...)
	}

	t.Provider, t.Types = provider, strings.Join(types, "/")
}

// innermostType returns the last provider namespace in segs and the types that
// follow it; segs holds pairs of a type and a name, or of "providers" and a
// namespace.
func innermostType(segs []string) (provider string, types []string) {
	for i := 0; i < len(segs); i += pairLen {
		if strings.EqualFold(segs[i], segProviders) && i+1 < len(segs) {
			provider, types = segs[i+1], nil
			continue
		}

		types = append(types, segs[i])
	}

	return provider, types
}

// operation names what a request with method does to t, the way role
// definitions and the Activity Log do, such as
// Microsoft.Network/virtualNetworks/subnets/write or
// Microsoft.Compute/virtualMachines/start/action. Without a resource type it
// is the verb alone.
func (t *armTarget) operation(method string) string {
	verb := operationVerb(method)
	if t.Types == "" {
		return verb
	}

	return t.Provider + "/" + t.Types + "/" + verb
}

// armOperation is the operation name of a request.
func armOperation(method, urlPath string) string {
	t, _ := parseTarget(method, urlPath)

	return t.operation(method)
}

// operationVerb is the verb of an HTTP method: read, write, delete, or action
// for a POST.
func operationVerb(method string) string {
	switch method {
	case http.MethodPut, http.MethodPatch:
		return verbWrite
	case http.MethodDelete:
		return verbDelete
	case http.MethodPost:
		return verbAction
	default:
		return verbRead
	}
}

// verbOf returns the verb of an operation name.
func verbOf(operation string) string {
	return operation[strings.LastIndexByte(operation, '/')+1:]
}

// isControlPlane reports whether a request path is an ARM control-plane path
// (under /subscriptions/). Data-plane URLs (blob/queue/table/Cosmos data) do
// not carry this prefix, so the containers and locks stages leave them alone.
func isControlPlane(urlPath string) bool {
	return strings.HasPrefix(strings.ToLower(urlPath), "/subscriptions/")
}
