package azure

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// The verbs that end an ARM operation name.
const (
	verbRead   = "read"
	verbWrite  = "write"
	verbDelete = "delete"
	verbAction = "action"
)

// armOperation names the ARM operation of a request the way role definitions
// and the Activity Log do, such as Microsoft.Network/virtualNetworks/write.
// For a path that names no resource type it is the verb alone.
func armOperation(method, urlPath string) string {
	verb := operationVerb(method)

	rp, ok := azurearm.ParsePath(urlPath)
	if !ok || rp.Provider == "" || rp.ResourceType == "" {
		return verb
	}

	return rp.Provider + "/" + rp.ResourceType + "/" + verb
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

// isAdministrative reports whether the Activity Log's Administrative category
// holds an operation on rp: a write, delete or action on a resource, and never
// a query of the log itself.
func isAdministrative(operation string, rp *azurearm.ResourcePath) bool {
	return verbOf(operation) != verbRead && rp.Provider != "" && rp.ResourceType != "" &&
		!strings.EqualFold(rp.Provider, "Microsoft.Insights")
}

// isControlPlane reports whether a request path is an ARM control-plane path
// (under /subscriptions/). Data-plane URLs (blob/queue/table/Cosmos data) do
// not carry this prefix, so the containers and locks stages leave them alone.
func isControlPlane(urlPath string) bool {
	return strings.HasPrefix(strings.ToLower(urlPath), "/subscriptions/")
}
