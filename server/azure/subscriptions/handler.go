// Package subscriptions implements the Azure Resource Manager subscriptions
// endpoints: the collection list, a single subscription Get, and the per-
// subscription locations list.
//
// A caller connecting an Azure account verifies the credential by listing the
// subscriptions it can reach (or getting the target subscription directly) and
// checking the target is among them. CLIs and IaC tools also call the locations
// endpoint at startup to validate a region. Without these the first step of any
// Azure workflow fails before any resource work begins.
//
// The provider decides which subscriptions exist
// (providers/azure/subscriptions); this package only shapes its answers.
package subscriptions

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

const (
	basePath = "/subscriptions"

	authorizationSource = "RoleBased"
	publicOffer         = "Public_2014-09-01"

	kindList      = "list"
	kindGet       = "get"
	kindLocations = "locations"

	partsGet       = 2
	partsLocations = 3
)

// Backend is what the server needs of the subscription provider: the
// subscriptions, and the check it makes on every ARM request.
type Backend interface {
	driver.Subscriptions
	driver.Directory
}

// Handler serves the subscriptions collection, a single subscription, and the
// per-subscription locations list.
type Handler struct {
	subs driver.Subscriptions
}

// New returns a handler that serves the subscriptions of subs.
func New(subs driver.Subscriptions) *Handler {
	return &Handler{subs: subs}
}

// route classifies a request path into one of the three shapes this handler
// serves, or returns ok=false for anything deeper (which belongs to the
// resource-group / resource handlers).
func route(urlPath string) (kind, id string, ok bool) {
	if strings.TrimSuffix(urlPath, "/") == basePath {
		return kindList, "", true
	}

	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) < partsGet || parts[0] != "subscriptions" {
		return "", "", false
	}

	switch len(parts) {
	case partsGet:
		return kindGet, parts[1], true
	case partsLocations:
		if strings.EqualFold(parts[2], kindLocations) {
			return kindLocations, parts[1], true
		}
	}

	return "", "", false
}

// claims accepts a GET of the subscriptions collection, a single subscription,
// or a subscription's locations list. Deeper paths
// (/subscriptions/{id}/resourceGroups/...) belong to the resource handlers.
func (*Handler) claims(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}

	_, _, ok := route(r.URL.Path)

	return ok
}

// Routes declares the subscription paths. Their keywords compare
// case-insensitively, so the route is a shape the router tries in declared
// order.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.ARM, []server.Route{{
		Service: "Microsoft.Resources", Owns: h.claims, APIVersion: server.APIVersionDated,
	}})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	kind, id, ok := route(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "unknown subscriptions path: "+r.URL.Path))
		return
	}

	switch kind {
	case kindList:
		h.list(w, r)
	case kindGet:
		h.get(w, r, id, func(s *driver.Subscription) any { return render(s) })
	case kindLocations:
		h.get(w, r, id, func(s *driver.Subscription) any { return listJSON{locations(s.ID)} })
	}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	subs, err := h.subs.ListSubscriptions(r.Context())
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	value := make([]subscriptionJSON, 0, len(subs))
	for i := range subs {
		value = append(value, render(&subs[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, listJSON{value})
}

// get answers with what body makes of subscription id.
func (h *Handler) get(w http.ResponseWriter, r *http.Request, id string, body func(*driver.Subscription) any) {
	s, err := h.subs.GetSubscription(r.Context(), id)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, body(s))
}

// subscriptionJSON is the Subscription object ARM returns for Get and List.
type subscriptionJSON struct {
	ID                  string            `json:"id"`
	SubscriptionID      string            `json:"subscriptionId"`
	DisplayName         string            `json:"displayName"`
	State               string            `json:"state"`
	TenantID            string            `json:"tenantId"`
	AuthorizationSource string            `json:"authorizationSource"`
	Policies            policiesJSON      `json:"subscriptionPolicies"`
	Tags                map[string]string `json:"tags,omitempty"`
}

type policiesJSON struct {
	LocationPlacementID string `json:"locationPlacementId"`
	QuotaID             string `json:"quotaId"`
	SpendingLimit       string `json:"spendingLimit"`
}

type listJSON struct {
	Value any `json:"value"`
}

func render(s *driver.Subscription) subscriptionJSON {
	return subscriptionJSON{
		ID:                  basePath + "/" + s.ID,
		SubscriptionID:      s.ID,
		DisplayName:         s.DisplayName,
		State:               s.State,
		TenantID:            s.TenantID,
		AuthorizationSource: authorizationSource,
		Policies: policiesJSON{
			LocationPlacementID: publicOffer,
			QuotaID:             publicOffer,
			SpendingLimit:       "Off",
		},
		Tags: s.Tags,
	}
}
