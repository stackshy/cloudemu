// Package monitor implements the Azure Monitor ARM resources (metricAlerts,
// actionGroups, activityLogAlerts, autoscaleSettings, scheduledQueryRules,
// dataCollectionRules, webtests and Microsoft.OperationsManagement/solutions),
// the microsoft.insights data plane (metrics, metricDefinitions,
// metricNamespaces) and diagnosticSettings against the insights and monitoring
// drivers. Real armmonitor clients hit these handlers
// the same way they hit management.azure.com.
package monitor

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	insightsdriver "github.com/stackshy/cloudemu/v2/services/insights/driver"
)

const (
	providerName    = "microsoft.insights"
	typeAlerts      = insightsdriver.TypeMetricAlerts
	typeActionGroup = insightsdriver.TypeActionGroups
	defaultLocation = "global"

	subCreateNotifications = "createNotifications"
	subNotificationStatus  = "notificationStatus"
)

// Handler serves the Azure Monitor ARM resource types over the insights driver,
// which validates them, fills in the computed fields and keeps the alarm engine
// in step.
type Handler struct {
	insights insightsdriver.Resources
	tests    insightsdriver.TestNotifications
	router   http.Handler
}

// New returns a monitor handler over d.
func New(d insightsdriver.Insights) *Handler {
	return &Handler{insights: d, tests: d}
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
		typeAlerts, typeActionGroup, insightsdriver.TypeActivityLogAlerts, insightsdriver.TypeAutoscaleSettings,
		insightsdriver.TypeScheduledQueryRules, insightsdriver.TypeDataCollectionRules, insightsdriver.TypeWebTests,
	}

	out := make([]servedType, 0, len(insightsTypes)+1)
	out = append(out, servedType{
		provider: insightsdriver.ProviderOperations, armNS: insightsdriver.ProviderOperations, typ: insightsdriver.TypeSolutions,
	})

	for _, t := range insightsTypes {
		out = append(out, servedType{provider: providerName, armNS: insightsdriver.ProviderInsights, typ: t})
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
		h.list(w, r, &rp, st)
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
		h.get(w, r, &rp, st)
	case http.MethodDelete:
		h.delete(w, r, &rp, st)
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

	in := resourceFromBody(rp, st, body)
	if err := h.checkWorkspace(r, st, in.Properties); err != nil {
		writeErr(w, err)
		return
	}

	res, created, err := h.insights.CreateOrUpdateResource(r.Context(), in, r.URL.Query().Get("api-version"))
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, createStatus(st.typ, created), toResourceJSON(st, res))
}

// createStatus is the documented Create Or Update status: metricAlerts and
// webtests answer 200 for a create and an update; the others 201 on create.
func createStatus(typ string, created bool) int {
	if !created || typ == typeAlerts || typ == insightsdriver.TypeWebTests {
		return http.StatusOK
	}

	return http.StatusCreated
}

// checkWorkspace refuses a solution whose workspace does not exist. The router
// answers for the workspace, whichever handler serves it.
func (h *Handler) checkWorkspace(r *http.Request, st servedType, props map[string]any) error {
	if st.typ != insightsdriver.TypeSolutions {
		return nil
	}

	ws, _ := props["workspaceResourceId"].(string)
	if ws != "" && resourceMissing(r, h.router, ws) {
		return cerrors.Newf(cerrors.InvalidArgument, "The workspace '%s' was not found.", ws)
	}

	return nil
}

func refOf(rp *azurearm.ResourcePath, st servedType) insightsdriver.ResourceRef {
	return insightsdriver.ResourceRef{
		Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup, Type: st.typ, Name: rp.ResourceName,
	}
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, st servedType) {
	res, err := h.insights.GetResource(r.Context(), refOf(rp, st))
	if err != nil {
		writeResourceErr(w, rp, st, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResourceJSON(st, res))
}

func writeNotFound(w http.ResponseWriter, rp *azurearm.ResourcePath, st servedType) {
	azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound",
		"The Resource '"+st.armNS+"/"+st.typ+"/"+rp.ResourceName+"' under resource group '"+rp.ResourceGroup+"' was not found.")
}

// writeResourceErr writes the error of an operation on the resource rp names.
func writeResourceErr(w http.ResponseWriter, rp *azurearm.ResourcePath, st servedType, err error) {
	if cerrors.IsNotFound(err) {
		writeNotFound(w, rp, st)
		return
	}

	writeErr(w, err)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, st servedType) {
	all, err := h.insights.ListResources(r.Context(), rp.Subscription, rp.ResourceGroup, st.typ)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := resourceListResponse{Value: make([]resourceResponse, 0, len(all))}
	for i := range all {
		out.Value = append(out.Value, toResourceJSON(st, &all[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, st servedType) {
	existed, err := h.insights.DeleteResource(r.Context(), refOf(rp, st))
	if err != nil {
		writeErr(w, err)
		return
	}

	// Azure DELETE is idempotent: a missing resource returns 204 No Content.
	if !existed {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// patch applies an ARM Update (HTTP PATCH): omitted top-level fields keep the
// stored value, supplied ones are merged over it, then the result is validated
// and stored like a PUT. Update on a missing resource is a 404.
func (h *Handler) patch(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, st servedType) {
	if rp.ResourceGroup == "" {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "missing resourceGroups segment")
		return
	}

	ref := refOf(rp, st)

	var body map[string]any
	if !azurearm.DecodeJSONFor(w, r, &body, func() bool { return h.exists(w, r, rp, st) }) {
		return
	}

	update := updateFromBody(body)

	if err := h.checkUpdatedWorkspace(r, st, ref, update.Properties); err != nil {
		writeResourceErr(w, rp, st, err)
		return
	}

	res, err := h.insights.UpdateResource(r.Context(), ref, update, r.URL.Query().Get("api-version"))
	if err != nil {
		writeResourceErr(w, rp, st, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResourceJSON(st, res))
}

// checkUpdatedWorkspace checks the workspace a solution has after an update,
// which is the stored one when the update names none.
func (h *Handler) checkUpdatedWorkspace(r *http.Request, st servedType, ref insightsdriver.ResourceRef, props map[string]any) error {
	if st.typ != insightsdriver.TypeSolutions {
		return nil
	}

	stored, err := h.insights.GetResource(r.Context(), ref)
	if err != nil {
		return err
	}

	if _, ok := props["workspaceResourceId"]; ok {
		return h.checkWorkspace(r, st, props)
	}

	return h.checkWorkspace(r, st, stored.Properties)
}

// exists reports whether the resource rp names is there, and writes the answer
// when it is not.
func (h *Handler) exists(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, st servedType) bool {
	if _, err := h.insights.GetResource(r.Context(), refOf(rp, st)); err != nil {
		writeResourceErr(w, rp, st, err)
		return false
	}

	return true
}

// PurgeResourceGroup deletes every resource and diagnostic setting in
// subscription/resourceGroup, so a resource-group delete cascades into them.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	return h.insights.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

// errorTable holds the ARM codes Azure Monitor answers its validation errors with.
func errorTable() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Reasons: map[string]azurearm.Entry{
		insightsdriver.ReasonInvalidDefinition: {Status: http.StatusBadRequest, Code: "BadRequest"},
		insightsdriver.ReasonInvalidDataFlow:   {Status: http.StatusBadRequest, Code: "InvalidPayload"},
	}})
}

// writeErr writes a store error.
func writeErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, errorTable(), err)
}
