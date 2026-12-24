package azurearm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
)

// ReadResource GETs the top-level resource of id through router and returns
// its status and decoded body. A child id (.../vaults/v/secrets/s) reads its
// top-level resource, since child resources have no uniform ARM read. It
// reports ok=false when there is no router or id names no provider resource.
func ReadResource(r *http.Request, router http.Handler, id string) (status int, body map[string]any, ok bool) {
	if router == nil {
		return 0, nil, false
	}

	rp, parsed := ParsePath(id)
	if !parsed || rp.Provider == "" || rp.ResourceType == "" || rp.ResourceName == "" {
		return 0, nil, false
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
	router.ServeHTTP(rec, req)

	_ = json.Unmarshal(rec.Body.Bytes(), &body)

	return rec.Code, body, true
}

// ResourceMissing reports whether id names a resource the server answers 404
// for with an ARM error, returning the resource's identity (Microsoft.X/type/name)
// and resource group for the error message. A type with no read handler (501)
// or a path another layer claims gets the benefit of the doubt.
func ResourceMissing(r *http.Request, router http.Handler, id string) (identity, group string, missing bool) {
	status, body, ok := ReadResource(r, router, id)
	if !ok || status != http.StatusNotFound {
		return "", "", false
	}

	env, _ := body["error"].(map[string]any)
	code, _ := env["code"].(string)

	if code == "" || strings.EqualFold(code, "NotImplemented") {
		return "", "", false
	}

	rp, _ := ParsePath(id)

	return rp.Provider + "/" + rp.ResourceType + "/" + rp.ResourceName, rp.ResourceGroup, true
}

// ResourceNotFoundMessage is the standard ARM text for a missing resource.
func ResourceNotFoundMessage(identity, group string) string {
	if group == "" {
		return fmt.Sprintf("The Resource '%s' was not found.", identity)
	}

	return fmt.Sprintf("The Resource '%s' under resource group '%s' was not found. "+
		"For more details please go to https://aka.ms/ARMResourceNotFoundFix", identity, group)
}
