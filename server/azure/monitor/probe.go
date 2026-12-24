package monitor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// readResource GETs the top-level resource of id through the ARM router and
// returns its status and decoded body. A child id (.../vaults/v/secrets/s)
// reads its top-level resource. It reports ok=false when there is no router or
// id names no provider resource.
func readResource(r *http.Request, router http.Handler, id string) (status int, body map[string]any, ok bool) {
	if router == nil {
		return 0, nil, false
	}

	rp, parsed := azurearm.ParsePath(id)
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

// resourceMissing reports whether id names a resource the server answers 404
// for with an ARM error. A type with no read handler (501) or a path another
// layer claims gets the benefit of the doubt.
func resourceMissing(r *http.Request, router http.Handler, id string) bool {
	status, body, ok := readResource(r, router, id)
	if !ok || status != http.StatusNotFound {
		return false
	}

	env, _ := body["error"].(map[string]any)
	code, _ := env["code"].(string)

	return code != "" && !strings.EqualFold(code, "NotImplemented")
}

// resourceLocation returns the location the server reports for id, or "".
func resourceLocation(r *http.Request, router http.Handler, id string) string {
	status, body, ok := readResource(r, router, id)
	if !ok || status != http.StatusOK {
		return ""
	}

	loc, _ := body["location"].(string)

	return loc
}
