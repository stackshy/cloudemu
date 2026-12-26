// Package tenants implements the Azure Resource Manager tenants list endpoint
// (GET /tenants).
//
// The tenants list is a global (non-subscription-scoped) management endpoint a
// caller hits when connecting an account: it is one of the first calls the
// Azure CLI and SDKs make to discover the directory a credential belongs to.
// Because the path does not start with /subscriptions/, it would otherwise fall
// through to the permissive blob-storage data-plane fallback and come back as a
// blob XML error; this handler claims it and answers with the ARM JSON shape.
package tenants

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

const basePath = "/tenants"

// Handler serves the global tenants list.
type Handler struct {
	tenants driver.Subscriptions
}

// New returns a handler that lists the tenants of the subscriptions in subs.
func New(subs driver.Subscriptions) *Handler {
	return &Handler{tenants: subs}
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts a GET of the /tenants collection. The path carries no deeper
// segments in the real API, so only the bare collection is claimed.
func (*Handler) claims(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == basePath
}

// Routes declares the tenants collection.
func (h *Handler) Routes() []server.Route {
	return []server.Route{{
		Service: "Microsoft.Resources", Match: server.Match{Template: basePath, Methods: []string{http.MethodGet}}, Owns: h.claims,
	}}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tenants, err := h.tenants.ListTenants(r.Context())
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	value := make([]map[string]any, 0, len(tenants))

	for i := range tenants {
		t := &tenants[i]
		value = append(value, map[string]any{
			"id":             basePath + "/" + t.ID,
			"tenantId":       t.ID,
			"tenantCategory": t.Category,
			"displayName":    t.DisplayName,
			"countryCode":    t.CountryCode,
			"defaultDomain":  t.DefaultDomain,
			"domains":        t.Domains,
			"tenantType":     t.Type,
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": value})
}
