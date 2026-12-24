package iam

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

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
// central resource-group gate. For a resource scope the top-level resource
// (the first provider/type/name after the group) is read through the ARM
// router, so every resource type the server serves is covered without this
// package knowing any of them. A child scope such as .../vaults/v/secrets/s is
// accepted when its top-level resource exists, since child resources have no
// uniform ARM read to ask.
//
// Only a 404 carrying an ARM JSON error counts as missing: a type with no read
// handler (501) or a path another layer claims is given the benefit of the doubt.
func (h *Handler) scopeResourceMissing(r *http.Request, scope string) (identity, group string, missing bool) {
	if h.router == nil {
		return "", "", false
	}

	rp, ok := azurearm.ParsePath(scope)
	if !ok || rp.Provider == "" || rp.ResourceType == "" || rp.ResourceName == "" {
		return "", "", false
	}

	root := "/subscriptions/" + rp.Subscription
	if rp.ResourceGroup != "" {
		root += "/resourceGroups/" + rp.ResourceGroup
	}

	root += "/providers/" + rp.Provider + "/" + rp.ResourceType + "/" + rp.ResourceName

	req := r.Clone(r.Context())
	req.Method = http.MethodGet
	req.URL.Path = root
	req.URL.RawPath = ""
	req.RequestURI = ""
	req.Body = http.NoBody
	req.ContentLength = 0
	req.Header.Del("If-Match")
	req.Header.Del("If-None-Match")

	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound || !isARMError(rec.Body.Bytes()) {
		return "", "", false
	}

	return rp.Provider + "/" + rp.ResourceType + "/" + rp.ResourceName, rp.ResourceGroup, true
}

// isARMError reports whether body is an ARM {"error":{"code":...}} envelope.
func isARMError(body []byte) bool {
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}

	if err := json.Unmarshal(body, &env); err != nil {
		return false
	}

	return env.Error.Code != "" && !strings.EqualFold(env.Error.Code, "NotImplemented")
}

// scopeNotFoundMessage is the standard ARM text for a missing resource.
func scopeNotFoundMessage(identity, group string) string {
	if group == "" {
		return fmt.Sprintf("The Resource '%s' was not found.", identity)
	}

	return fmt.Sprintf("The Resource '%s' under resource group '%s' was not found. "+
		"For more details please go to https://aka.ms/ARMResourceNotFoundFix", identity, group)
}
