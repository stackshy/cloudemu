package iam

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// scopeResourceMissing reports whether scope names a resource that does not
// exist, returning the resource's ARM identity (Microsoft.X/type/name) and its
// resource group for the error message. Real ARM refuses a role assignment at
// a scope that is not there with 404 ResourceNotFound.
//
// Only a resource scope is checked: subscription and management group scopes
// are not modeled as stored resources (the emulator answers for any
// subscription id), and a resource group scope is already covered by the
// central resource-group gate. The top-level resource is read through the ARM
// router, so every resource type the server serves is covered.
func (h *Handler) scopeResourceMissing(r *http.Request, scope string) (identity, group string, missing bool) {
	return azurearm.ResourceMissing(r, h.router, scope)
}

// scopeNotFoundMessage is the standard ARM text for a missing resource.
func scopeNotFoundMessage(identity, group string) string {
	return azurearm.ResourceNotFoundMessage(identity, group)
}
