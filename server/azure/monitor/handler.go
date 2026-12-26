// Package monitor implements the Azure Monitor ARM resources (metricAlerts,
// actionGroups, activityLogAlerts, autoscaleSettings, scheduledQueryRules,
// dataCollectionRules, webtests and Microsoft.OperationsManagement/solutions),
// the microsoft.insights data plane (metrics, metricDefinitions,
// metricNamespaces) and diagnosticSettings against the persisted insights store
// and a CloudEmu monitoring driver. Real armmonitor clients hit these handlers
// the same way they hit management.azure.com.
package monitor

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	insightsprov "github.com/stackshy/cloudemu/v2/providers/azure/insights"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	providerName    = "microsoft.insights"
	typeAlerts      = insightsprov.TypeMetricAlerts
	typeActionGroup = insightsprov.TypeActionGroups
	typeActivityLog = insightsprov.TypeActivityLogAlerts
	defaultLocation = "global"

	subCreateNotifications = "createNotifications"
	subNotificationStatus  = "notificationStatus"
)

// actionGroupRegistrar is the optional driver capability that lets the handler
// wire an action group's receivers into the alarm-evaluation engine, so a metric
// alert that names the group delivers to its receivers on a breach. The Azure
// Monitor mock implements it; a driver that does not simply skips the wiring.
type actionGroupRegistrar interface {
	RegisterActionGroup(id string, properties map[string]any)
	UnregisterActionGroup(id string)
}

// Handler serves the Azure Monitor ARM resource types. Resources live in the
// insights store, which validates them and fills in computed fields;
// metricAlerts additionally register the named metric with the driver so the
// alarm evaluates, and actionGroups register their receivers so a breach
// delivers to them.
type Handler struct {
	mon    mondriver.Monitoring
	store  *insightsprov.Mock
	router http.Handler
}

// New returns a monitor handler over store. A nil store gives the handler a
// private one.
func New(m mondriver.Monitoring, store *insightsprov.Mock) *Handler {
	if store == nil {
		store = insightsprov.New(nil)
	}

	return &Handler{mon: m, store: store}
}

// SetRouter installs the ARM router used to confirm that a resource a
// solution links to exists.
func (h *Handler) SetRouter(router http.Handler) {
	h.router = router
}

// servedType is one (provider, type) pair this handler serves.
type servedType struct {
	provider string // namespace used in ids
	armNS    string // namespace used in the ARM type
	typ      string
}

func servedTypes() []servedType {
	insightsTypes := []string{
		typeAlerts, typeActionGroup, typeActivityLog, insightsprov.TypeAutoscaleSettings,
		insightsprov.TypeScheduledQueryRules, insightsprov.TypeDataCollectionRules, insightsprov.TypeWebTests,
	}

	out := make([]servedType, 0, len(insightsTypes)+1)
	out = append(out, servedType{
		provider: insightsprov.ProviderOperations, armNS: insightsprov.ProviderOperations, typ: insightsprov.TypeSolutions,
	})

	for _, t := range insightsTypes {
		out = append(out, servedType{provider: providerName, armNS: insightsprov.ProviderInsights, typ: t})
	}

	return out
}

// lookupType maps a request's provider and type (case-insensitive) to the
// served type.
func lookupType(provider, resourceType string) (servedType, bool) {
	for _, st := range servedTypes() {
		if strings.EqualFold(st.armNS, provider) && strings.EqualFold(st.typ, resourceType) {
			return st, true
		}
	}

	return servedType{}, false
}

// canonicalType maps an incoming Microsoft.Insights resource type to the stored
// kind, or "" when this handler does not serve it.
func canonicalType(resourceType string) string {
	st, ok := lookupType(insightsprov.ProviderInsights, resourceType)
	if !ok {
		return ""
	}

	return st.typ
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims returns true for ARM URLs targeting a resource type this handler
// serves. The provider name is matched case-insensitively because real
// armmonitor clients emit "Microsoft.Insights" while other tooling emits the
// lowercase form.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	_, ok = lookupType(rp.Provider, rp.ResourceType)

	return ok
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	types := servedTypes()
	routes := make([]server.Route, 0, len(types))

	for _, st := range types {
		routes = append(routes, server.Route{
			Service: st.armNS, Match: server.Match{ARM: &server.ARMType{Namespace: st.armNS, Type: st.typ}}, Owns: h.claims,
		})
	}

	return routes
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	st, _ := lookupType(rp.Provider, rp.ResourceType)

	if rp.ResourceName == "" {
		h.list(w, &rp, st)
		return
	}

	if st.typ == typeActionGroup && h.serveActionGroupChild(w, r, &rp) {
		return
	}

	if azurearm.GuardLeaf(w, r, &rp, "networkSecurityPerimeterConfigurations") {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdate(w, r, &rp, st)
	case http.MethodPatch:
		h.patch(w, r, &rp, st)
	case http.MethodGet:
		h.get(w, &rp, st)
	case http.MethodDelete:
		h.delete(w, &rp, st)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) createOrUpdate(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, st servedType) {
	if rp.ResourceGroup == "" {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "missing resourceGroups segment")
		return
	}

	var body map[string]any
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	res := resourceFromBody(rp, st, body)

	created, ok := h.save(w, r, rp, res)
	if !ok {
		return
	}

	azurearm.WriteJSON(w, createStatus(st.typ, created), toResourceJSON(st, res))
}

// createStatus is the documented Create Or Update status: metricAlerts and
// webtests answer 200 for a create and an update; the others 201 on create.
func createStatus(typ string, created bool) int {
	if !created || typ == typeAlerts || typ == insightsprov.TypeWebTests {
		return http.StatusOK
	}

	return http.StatusCreated
}

// save checks references, stores res and runs the driver-side wiring. On a
// wiring failure the previous version is put back.
func (h *Handler) save(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, res *insightsprov.Resource,
) (created, ok bool) {
	if err := h.checkReferences(r, res); err != nil {
		writeErr(w, err)
		return false, false
	}

	prev, hadPrev := h.store.Get(res.Subscription, res.ResourceGroup, res.Type, res.Name)

	_, created, err := h.store.Put(res, r.URL.Query().Get("api-version"))
	if err != nil {
		writeErr(w, err)
		return false, false
	}

	if err := h.applySideEffects(r, rp, res.Type, res.Properties); err != nil {
		if hadPrev {
			h.store.PutBack(prev)
		} else {
			h.store.Delete(res.Subscription, res.ResourceGroup, res.Type, res.Name)
		}

		writeErr(w, err)

		return false, false
	}

	return created, true
}

// checkReferences validates the resources a definition links to: a metric
// alert's action groups, and a solution's workspace.
func (h *Handler) checkReferences(r *http.Request, res *insightsprov.Resource) error {
	switch res.Type {
	case typeAlerts:
		return h.validateActionGroupRefs(actionGroupIDs(res.Properties))
	case insightsprov.TypeSolutions:
		ws, _ := res.Properties["workspaceResourceId"].(string)
		if ws != "" && resourceMissing(r, h.router, ws) {
			return cerrors.Newf(cerrors.InvalidArgument, "The workspace '%s' was not found.", ws)
		}
	}

	return nil
}

func (h *Handler) get(w http.ResponseWriter, rp *azurearm.ResourcePath, st servedType) {
	res, ok := h.store.Get(rp.Subscription, rp.ResourceGroup, st.typ, rp.ResourceName)
	if !ok {
		writeNotFound(w, rp, st)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResourceJSON(st, res))
}

func writeNotFound(w http.ResponseWriter, rp *azurearm.ResourcePath, st servedType) {
	azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound",
		"The Resource '"+st.armNS+"/"+st.typ+"/"+rp.ResourceName+"' under resource group '"+rp.ResourceGroup+"' was not found.")
}

func (h *Handler) list(w http.ResponseWriter, rp *azurearm.ResourcePath, st servedType) {
	all := h.store.List(rp.Subscription, rp.ResourceGroup, st.typ)

	out := resourceListResponse{Value: make([]resourceResponse, 0, len(all))}
	for _, res := range all {
		out.Value = append(out.Value, toResourceJSON(st, res))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) delete(w http.ResponseWriter, rp *azurearm.ResourcePath, st servedType) {
	// Deleting an action group still referenced by a metricAlert or
	// activityLogAlert is rejected: a breach could no longer resolve it.
	if st.typ == typeActionGroup {
		if ref := h.actionGroupInUse(actionGroupID(rp)); ref != "" {
			azurearm.WriteCErr(w, cerrors.Newf(cerrors.FailedPrecondition,
				"action group %q is in use by %s and cannot be deleted", rp.ResourceName, ref))

			return
		}
	}

	// Azure DELETE is idempotent: a missing resource returns 204 No Content.
	if !h.store.Delete(rp.Subscription, rp.ResourceGroup, st.typ, rp.ResourceName) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	switch st.typ {
	case typeAlerts:
		if !h.alertNameInUse(rp.ResourceName) {
			_ = h.mon.DeleteAlarm(context.Background(), rp.ResourceName)
		}
	case typeActionGroup:
		h.unregisterActionGroup(rp)
	}

	w.WriteHeader(http.StatusOK)
}

// patch applies an ARM Update (HTTP PATCH) over a stored resource under nil-mask
// semantics: omitted top-level fields are preserved, supplied ones are merged
// over the stored value, then the result is validated and stored like a PUT.
// Update on a missing resource is a 404.
func (h *Handler) patch(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, st servedType) {
	if rp.ResourceGroup == "" {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "missing resourceGroups segment")
		return
	}

	existing, ok := h.store.Get(rp.Subscription, rp.ResourceGroup, st.typ, rp.ResourceName)
	if !ok {
		writeNotFound(w, rp, st)
		return
	}

	var body map[string]any
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	merged := mergeResource(existing, resourceFromBody(rp, st, body), body)

	if _, ok := h.save(w, r, rp, merged); !ok {
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResourceJSON(st, merged))
}

// applySideEffects runs the driver-side wiring a resource's stored properties
// imply: metricAlerts register/refresh the evaluated alarm, actionGroups
// register/refresh their receivers.
func (h *Handler) applySideEffects(r *http.Request, rp *azurearm.ResourcePath, kind string, props map[string]any) error {
	switch kind {
	case typeAlerts:
		return h.registerAlarm(r, rp.ResourceName, props)
	case typeActionGroup:
		h.registerActionGroup(rp, props)
	}

	return nil
}

// registerActionGroup wires an action group's receivers into the alarm engine
// under its ARM resource id when the driver supports it.
func (h *Handler) registerActionGroup(rp *azurearm.ResourcePath, props map[string]any) {
	reg, ok := h.mon.(actionGroupRegistrar)
	if !ok {
		return
	}

	reg.RegisterActionGroup(actionGroupID(rp), props)
}

// unregisterActionGroup removes an action group's receiver wiring on delete.
func (h *Handler) unregisterActionGroup(rp *azurearm.ResourcePath) {
	reg, ok := h.mon.(actionGroupRegistrar)
	if !ok {
		return
	}

	reg.UnregisterActionGroup(actionGroupID(rp))
}

// PurgeResourceGroup deletes every resource and diagnostic setting in
// subscription/resourceGroup, so a resource-group delete cascades into them.
// The action-group in-use guard does not apply: the alerts that reference a
// group go with it.
func (h *Handler) PurgeResourceGroup(_ context.Context, subscription, resourceGroup string) error {
	for _, res := range h.store.PurgeResourceGroup(subscription, resourceGroup) {
		rp := &azurearm.ResourcePath{Subscription: res.Subscription, ResourceGroup: res.ResourceGroup, ResourceName: res.Name}

		switch res.Type {
		case typeAlerts:
			// The alarm engine keys on the bare name, so keep it while another
			// group still holds a same-named alert.
			if !h.alertNameInUse(res.Name) {
				_ = h.mon.DeleteAlarm(context.Background(), res.Name)
			}
		case typeActionGroup:
			h.unregisterActionGroup(rp)
		}
	}

	return nil
}

func (h *Handler) alertNameInUse(name string) bool {
	for _, res := range h.store.ListType(typeAlerts) {
		if res.Name == name {
			return true
		}
	}

	return false
}

// actionGroupID builds the ARM resource id a metric alert references an action
// group by (properties.actions[].actionGroupId).
func actionGroupID(rp *azurearm.ResourcePath) string {
	return azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeActionGroup, rp.ResourceName)
}

// errorTable holds the ARM codes Azure Monitor answers its validation errors with.
func errorTable() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Reasons: map[string]azurearm.Entry{
		insightsprov.ReasonInvalidProperty:     {Status: http.StatusBadRequest, Code: "BadRequest"},
		insightsprov.ReasonMalformedProperties: {Status: http.StatusBadRequest, Code: "InvalidPayload"},
	}})
}

// writeErr writes a store error.
func writeErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, errorTable(), err)
}
