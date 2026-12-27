// Package providers implements the Azure Resource Manager resource-providers
// endpoints at subscription and tenant scope:
//
//	GET  /subscriptions/{sub}/providers
//	GET  /subscriptions/{sub}/providers/{namespace}
//	GET  /subscriptions/{sub}/providers/{namespace}/resourceTypes
//	POST /subscriptions/{sub}/providers/{namespace}/register
//	POST /subscriptions/{sub}/providers/{namespace}/unregister
//	GET  /providers
//	GET  /providers/{namespace}
//	GET  /subscriptions/{sub}/providers/Microsoft.Features/features
//	GET  /subscriptions/{sub}/providers/Microsoft.Features/providers/{namespace}/features
//
// The preview-feature listings (Microsoft.Features, api-version 2021-07-01)
// are empty: cloudemu models no preview features, and Terraform's
// azurerm_resource_provider_registration reads them before it registers.
//
// CLIs and IaC tools (Terraform, az, the SDKs) call this surface at startup to
// discover which resource providers a subscription can use and to register the
// ones a deployment needs.
//
// The catalog (namespaces, resource types, api-versions, initial state) and the
// per-subscription registration state live in
// providers/azure/rpregistration. Register and unregister
// reach their terminal state at once: real Azure passes through Registering
// and Unregistering asynchronously, and the SDK calls return the provider
// directly without polling.
package providers

import (
	"cmp"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/rpregistration/driver"
)

const (
	registrationPolicy = "RegistrationRequired"

	actionRegister      = "register"
	actionUnregister    = "unregister"
	actionResourceTypes = "resourcetypes"

	providersSegment = "providers"
	valueKey         = "value"

	partsTenantList = 1 // providers
	partsTenantGet  = 2 // providers/{namespace}
	partsList       = 3 // subscriptions/{sub}/providers
	partsGet        = 4 // subscriptions/{sub}/providers/{namespace}
	partsAction     = 5 // subscriptions/{sub}/providers/{namespace}/{action}
	partsFeatures   = 7 // subscriptions/{sub}/providers/Microsoft.Features/providers/{namespace}/features

	featuresNamespace = "microsoft.features"
	featuresSegment   = "features"
)

// kind classifies a matched request path.
type kind int

const (
	kindNone kind = iota
	kindList
	kindGet
	kindRegister
	kindUnregister
	kindResourceTypes
	kindTenantList
	kindTenantGet
	kindFeatures
)

// Backend is what the handler needs of the registration provider: the
// registration operations, the rule the server applies to other requests, and
// the catalog.
type Backend interface {
	driver.Registrations
	driver.Admission
	driver.Catalog
}

// Handler serves the resource-providers endpoints over a persisted
// registration store.
type Handler struct {
	store Backend
	// inventory reports whether a subscription has resources of a namespace.
	// Nil counts none.
	inventory func(r *http.Request, sub, namespace string) bool
}

// SetInventory installs the check unregister uses to refuse a namespace the
// subscription still has resources of.
func (h *Handler) SetInventory(fn func(r *http.Request, sub, namespace string) bool) {
	h.inventory = fn
}

func (h *Handler) inUse(r *http.Request, sub, namespace string) bool {
	return h.inventory != nil && h.inventory(r, sub, namespace)
}

// Register registers a namespace for a subscription, the way a template
// deployment registers the providers its resources use. Namespaces outside
// the catalog are not tracked.
func (h *Handler) Register(sub, namespace string) {
	if name, _, ok := h.store.InitialState(namespace); ok {
		h.store.RegisterForDeployment(sub, name)
	}
}

// New returns a providers handler over store.
func New(store Backend) *Handler {
	return &Handler{store: store}
}

// route classifies urlPath (and method) into one of the served shapes.
func route(method, urlPath string) (k kind, namespace string) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")

	if parts[0] == providersSegment {
		return tenantRoute(method, parts)
	}

	if len(parts) < partsList || parts[0] != "subscriptions" || parts[2] != "providers" {
		return kindNone, ""
	}

	if method == http.MethodGet && isFeaturesListing(parts) {
		return kindFeatures, ""
	}

	switch len(parts) {
	case partsList:
		if method == http.MethodGet {
			return kindList, ""
		}
	case partsGet:
		if method == http.MethodGet {
			return kindGet, parts[3]
		}
	case partsAction:
		return actionKind(method, parts[3], parts[4])
	}

	return kindNone, ""
}

// isFeaturesListing matches the subscription-wide and per-namespace
// Microsoft.Features feature listings.
func isFeaturesListing(parts []string) bool {
	if len(parts) < partsAction || !strings.EqualFold(parts[3], featuresNamespace) {
		return false
	}

	switch len(parts) {
	case partsAction:
		return strings.EqualFold(parts[4], featuresSegment)
	case partsFeatures:
		return strings.EqualFold(parts[4], providersSegment) && strings.EqualFold(parts[6], featuresSegment)
	}

	return false
}

// tenantRoute resolves GET /providers and GET /providers/{namespace}.
func tenantRoute(method string, parts []string) (k kind, namespace string) {
	if method != http.MethodGet {
		return kindNone, ""
	}

	switch len(parts) {
	case partsTenantList:
		return kindTenantList, ""
	case partsTenantGet:
		return kindTenantGet, parts[1]
	}

	return kindNone, ""
}

// actionKind resolves the register / unregister POST actions and the
// resourceTypes listing.
func actionKind(method, namespace, action string) (k kind, ns string) {
	switch a := strings.ToLower(action); {
	case method == http.MethodPost && a == actionRegister:
		return kindRegister, namespace
	case method == http.MethodPost && a == actionUnregister:
		return kindUnregister, namespace
	case method == http.MethodGet && a == actionResourceTypes:
		return kindResourceTypes, namespace
	}

	return kindNone, ""
}

// claims accepts the providers list, a single-namespace get, its resource
// types and the register / unregister actions. Deeper provider paths
// (/providers/{namespace}/{resourceType}/...) belong to the service handlers.
// The tenant-scope paths share their shape with a blob container named
// "providers", so they are claimed only for an ARM request (one carrying an
// api-version) and, for a single provider, only for a namespace in the
// catalog.
func (h *Handler) claims(r *http.Request) bool {
	k, ns := route(r.Method, r.URL.Path)
	if k == kindNone {
		return false
	}

	if k != kindTenantList && k != kindTenantGet {
		return true
	}

	_, _, known := h.store.InitialState(ns)

	return r.URL.Query().Has("api-version") && (k == kindTenantList || known)
}

// Routes declares the provider registration paths at subscription and tenant
// scope. They sit beside the resource paths of every namespace, so the route
// is a shape the router tries in declared order.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.ARM, []server.Route{{
		Service: "Microsoft.Resources", Owns: h.claims, APIVersion: server.APIVersionDated,
	}})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	k, namespace := route(r.Method, r.URL.Path)
	sub := subscriptionID(r.URL.Path)

	if k == kindList || k == kindTenantList {
		h.serveList(w, r, sub)
		return
	}

	if k == kindFeatures {
		azurearm.WriteJSON(w, http.StatusOK, map[string]any{valueKey: []any{}})
		return
	}

	e, ok := h.store.GetProvider(namespace)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceNamespace,
			"The resource namespace '"+namespace+"' is invalid."))

		return
	}

	if k == kindResourceTypes {
		azurearm.WriteJSON(w, http.StatusOK, map[string]any{valueKey: renderTypes(e)})
		return
	}

	state, err := h.stateFor(r, k, sub, e)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, render(sub, e, state))
}

// stateFor runs a register, unregister or get and returns the state the
// namespace is in after it.
func (h *Handler) stateFor(r *http.Request, k kind, sub string, e *driver.Provider) (string, error) {
	var (
		reg *driver.Registration
		err error
	)

	switch k { //nolint:exhaustive // the other kinds are answered before
	case kindTenantGet:
		return "", nil
	case kindRegister:
		reg, err = h.store.RegisterProvider(r.Context(), sub, e.Namespace)
	case kindUnregister:
		reg, err = h.store.UnregisterProvider(r.Context(), sub, e.Namespace, h.inUse(r, sub, e.Namespace))
	default:
		reg, err = h.store.GetRegistration(r.Context(), sub, e.Namespace)
		if cerrors.IsNotFound(err) {
			return e.State, nil
		}
	}

	if err != nil {
		return "", err
	}

	return reg.State, nil
}

func (h *Handler) serveList(w http.ResponseWriter, r *http.Request, sub string) {
	states := map[string]string{}

	if sub != "" {
		regs, err := h.store.ListRegistrations(r.Context(), sub)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		for i := range regs {
			states[strings.ToLower(regs[i].Namespace)] = regs[i].State
		}
	}

	all := h.store.ListProviders()
	value := make([]map[string]any, 0, len(all))

	for i := range all {
		value = append(value, render(sub, &all[i], cmp.Or(states[strings.ToLower(all[i].Namespace)], all[i].State)))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{valueKey: value})
}

// AdmitWrite applies the registration rule to a create, update or action in
// namespace: it reports false with the ARM error when the subscription has
// unregistered the namespace. Namespaces outside the catalog are not tracked.
func (h *Handler) AdmitWrite(sub, namespace string) (ok bool, message string) {
	name, state, known := h.store.InitialState(namespace)
	if !known {
		return true, ""
	}

	if err := h.store.AdmitWrite(sub, name, state); err != nil {
		return false, cerrors.Message(err)
	}

	return true, ""
}

// render builds the ARM Provider JSON object for one entry. At tenant scope
// (sub == "") a provider carries no registration state.
func render(sub string, e *driver.Provider, state string) map[string]any {
	out := map[string]any{
		"id":            "/providers/" + e.Namespace,
		"namespace":     e.Namespace,
		"resourceTypes": renderTypes(e),
	}

	if sub != "" {
		out["id"] = "/subscriptions/" + sub + "/providers/" + e.Namespace
		out["registrationState"] = state
		out["registrationPolicy"] = registrationPolicy
	}

	return out
}

func renderTypes(e *driver.Provider) []map[string]any {
	types := make([]map[string]any, 0, len(e.ResourceTypes))
	for _, rt := range e.ResourceTypes {
		types = append(types, map[string]any{
			"resourceType": rt.Name,
			"locations":    rt.Locations,
			"apiVersions":  rt.APIVersions,
		})
	}

	return types
}

// subscriptionID pulls the {sub} segment out of an ARM providers path, empty
// at tenant scope.
func subscriptionID(urlPath string) string {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) >= partsList && parts[0] == "subscriptions" {
		return parts[1]
	}

	return ""
}
