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
// The catalog (namespaces, resource types, initial state) is static and lives
// here; the per-subscription registration state and its rules live in
// providers/azure/rpregistration so they persist. Register and unregister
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

	defaultAPIVersion = "2021-04-01"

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

// resourceType is one entry in a provider's resourceTypes list.
type resourceType struct {
	name      string
	locations []string
}

// providerEntry is one resource provider in the static catalog and the state
// a subscription starts with.
type providerEntry struct {
	namespace     string
	resourceTypes []resourceType
	state         string
}

// Backend is what the handler needs of the registration provider: the
// registration operations, and the rule the server applies to other requests.
type Backend interface {
	driver.Registrations
	driver.Admission
}

// Handler serves the resource-providers endpoints over a persisted
// registration store.
type Handler struct {
	order []string // lowercased keys, stable list order
	byKey map[string]*providerEntry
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
	if e, ok := h.byKey[strings.ToLower(namespace)]; ok {
		h.store.RegisterForDeployment(sub, e.namespace)
	}
}

// New returns a providers handler over store, seeded with the namespaces
// cloudemu emulates.
func New(store Backend) *Handler {
	entries := defaultProviders()

	h := &Handler{
		order: make([]string, 0, len(entries)),
		byKey: make(map[string]*providerEntry, len(entries)),
		store: store,
	}

	for i := range entries {
		e := entries[i]
		key := strings.ToLower(e.namespace)
		h.order = append(h.order, key)
		h.byKey[key] = &e
	}

	return h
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

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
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

	_, known := h.byKey[strings.ToLower(ns)]

	return r.URL.Query().Has("api-version") && (k == kindTenantList || known)
}

// Routes declares the provider registration paths at subscription and tenant
// scope. They sit beside the resource paths of every namespace, so the route
// is a shape the router tries in declared order.
func (h *Handler) Routes() []server.Route {
	return []server.Route{{Service: "Microsoft.Resources", Owns: h.claims}}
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

	e, ok := h.byKey[strings.ToLower(namespace)]
	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "InvalidResourceNamespace",
			"The resource namespace '"+namespace+"' is invalid.")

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
func (h *Handler) stateFor(r *http.Request, k kind, sub string, e *providerEntry) (string, error) {
	var (
		reg *driver.Registration
		err error
	)

	switch k { //nolint:exhaustive // the other kinds are answered before
	case kindTenantGet:
		return "", nil
	case kindRegister:
		reg, err = h.store.RegisterProvider(r.Context(), sub, e.namespace)
	case kindUnregister:
		reg, err = h.store.UnregisterProvider(r.Context(), sub, e.namespace, h.inUse(r, sub, e.namespace))
	default:
		reg, err = h.store.GetRegistration(r.Context(), sub, e.namespace)
		if cerrors.IsNotFound(err) {
			return e.state, nil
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

	value := make([]map[string]any, 0, len(h.order))

	for _, key := range h.order {
		e := h.byKey[key]
		value = append(value, render(sub, e, cmp.Or(states[key], e.state)))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{valueKey: value})
}

// AdmitWrite applies the registration rule to a create, update or action in
// namespace: it reports false with the ARM error when the subscription has
// unregistered the namespace. Namespaces outside the catalog are not tracked.
func (h *Handler) AdmitWrite(sub, namespace string) (ok bool, message string) {
	e, known := h.byKey[strings.ToLower(namespace)]
	if !known {
		return true, ""
	}

	if err := h.store.AdmitWrite(sub, e.namespace, e.state); err != nil {
		return false, cerrors.Message(err)
	}

	return true, ""
}

// render builds the ARM Provider JSON object for one entry. At tenant scope
// (sub == "") a provider carries no registration state.
func render(sub string, e *providerEntry, state string) map[string]any {
	out := map[string]any{
		"id":            "/providers/" + e.namespace,
		"namespace":     e.namespace,
		"resourceTypes": renderTypes(e),
	}

	if sub != "" {
		out["id"] = "/subscriptions/" + sub + "/providers/" + e.namespace
		out["registrationState"] = state
		out["registrationPolicy"] = registrationPolicy
	}

	return out
}

func renderTypes(e *providerEntry) []map[string]any {
	types := make([]map[string]any, 0, len(e.resourceTypes))
	for _, rt := range e.resourceTypes {
		types = append(types, map[string]any{
			"resourceType": rt.name,
			"locations":    rt.locations,
			"apiVersions":  []string{defaultAPIVersion},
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
