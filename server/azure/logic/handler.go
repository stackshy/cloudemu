// Package logic serves the Azure Logic Apps (Consumption) workflows ARM API
// (Microsoft.Logic/workflows). Real armlogic WorkflowsClient requests hit this
// handler the same way they hit management.azure.com.
//
// Every operation is synchronous (sync-200/201): CreateOrUpdate, Update, Delete,
// enable and disable complete in-line, so there is no long-running-operation
// plumbing to wire. Of the trigger sub-resources only
// POST .../triggers/{trigger}/listCallbackUrl is served; the other trigger,
// run and version URLs are not claimed by the route (see
// docs/coverage/nongoals/logic.md).
package logic

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/logic/driver"
)

const (
	providerName           = "Microsoft.Logic"
	resourceType           = "workflows"
	armType                = providerName + "/" + resourceType
	actionEnable           = "enable"
	actionDisable          = "disable"
	subTriggers            = "triggers"
	actionListCallbackURL  = "listCallbackUrl"
	topParam               = "$top"
	skipTokenParam         = "$skiptoken"
	codeInvalidRequestBody = "InvalidRequestContent"
	codeInvalidQueryParam  = "InvalidQueryParameterValue"
)

// Handler serves Microsoft.Logic/workflows ARM requests.
type Handler struct {
	store driver.Workflows
}

// New returns a Logic Apps workflows handler backed by store.
func New(store driver.Workflows) *Handler {
	return &Handler{store: store}
}

// claims reports whether r targets a workflows ARM URL: the collection, a
// single workflow, its enable / disable action, or a trigger's listCallbackUrl
// action. The provider and type are matched case-insensitively because SDK URL
// templates and hand-written tooling differ in casing.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	if !strings.EqualFold(rp.Provider, providerName) || !strings.EqualFold(rp.ResourceType, resourceType) {
		return false
	}

	switch strings.ToLower(rp.SubResource) {
	case "":
		return true
	case actionEnable, actionDisable:
		return rp.SubResourceName == ""
	case strings.ToLower(subTriggers):
		return isListCallbackURL(&rp)
	default:
		return false
	}
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, resourceType)
}

// isListCallbackURL reports whether rp is .../triggers/{trigger}/listCallbackUrl.
func isListCallbackURL(rp *azurearm.ResourcePath) bool {
	return strings.EqualFold(rp.SubResource, subTriggers) && rp.SubResourceName != "" &&
		strings.EqualFold(rp.SubResourceAction, actionListCallbackURL)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))
		return
	}

	// A collection URL (no resource name) is a list: by resource group when the
	// path carried one, otherwise by subscription.
	if rp.ResourceName == "" {
		h.list(w, r, &rp)
		return
	}

	if isListCallbackURL(&rp) {
		h.listCallbackURL(w, r, &rp)
		return
	}

	if rp.SubResource != "" {
		h.action(w, r, &rp)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdate(w, r, &rp)
	case http.MethodPatch:
		h.update(w, r, &rp)
	case http.MethodGet:
		h.get(w, r, &rp)
	case http.MethodDelete:
		h.delete(w, r, &rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createOrUpdate(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	var req workflowRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	in := driver.Input{
		Location: req.Location,
		Tags:     req.Tags,
		Identity: toDriverIdentity(req.Identity),
	}

	if p := req.Properties; p != nil {
		in.State = p.State
		in.Definition = p.Definition
		in.Parameters = p.Parameters
		in.AccessControl = p.AccessControl
		in.IntegrationAccount = p.IntegrationAccount
		in.IntegrationServiceEnvironment = p.IntegrationServiceEnvironment
		in.Sku = p.Sku
	}

	wf, created, err := h.store.CreateOrUpdate(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, &in)
	if err != nil {
		writeErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, toResponse(&wf))
}

// update applies an ARM PATCH by decoding the body and handing it to the
// store, which merges it under its own lock. An empty body (armlogic's
// WorkflowsClient.Update sends none) is an empty patch: it moves only version
// and changedTime. A PATCH on a missing workflow is a 404.
func (h *Handler) update(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	req, ok := decodeOptionalJSON(w, r)
	if !ok {
		return
	}

	wf, err := h.store.Update(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, toPatch(req))
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResponse(&wf))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	wf, err := h.store.Get(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toResponse(&wf))
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.store.Delete(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		writeErr(w, err)
		return
	}

	// ARM DELETE is idempotent. A missing resource returns 204 No Content. A
	// deleted one returns 200 OK. The armlogic client accepts both.
	if existed {
		w.WriteHeader(http.StatusOK)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// action serves POST .../workflows/{name}/enable and .../disable, which switch
// properties.state and answer 200 with an empty body.
func (h *Handler) action(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	toggle := h.store.Enable
	if strings.EqualFold(rp.SubResource, actionDisable) {
		toggle = h.store.Disable
	}

	if _, err := toggle(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// listCallbackURL serves POST .../triggers/{trigger}/listCallbackUrl in the
// armlogic WorkflowTriggerCallbackURL shape.
func (h *Handler) listCallbackURL(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	cb, err := h.store.ListCallbackURL(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName,
		rp.SubResourceName)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toCallbackResponse(&cb))
}

// list serves the resource-group and subscription listings. $top bounds the
// page; when more workflows remain the response carries a nextLink that
// repeats the request with an opaque $skiptoken. Without $top every workflow is
// returned in one page. $filter is not honored (a documented non-goal).
func (h *Handler) list(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	top, ok := parseTop(w, r)
	if !ok {
		return
	}

	var (
		items []driver.Workflow
		err   error
	)

	if rp.ResourceGroup != "" {
		items, err = h.store.ListByResourceGroup(r.Context(), rp.Subscription, rp.ResourceGroup)
	} else {
		items, err = h.store.ListBySubscription(r.Context(), rp.Subscription)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	if top == 0 {
		top = max(len(items), 1)
	}

	page, err := pagination.KeyedPage(items,
		func(wf driver.Workflow) []string { return []string{strings.ToLower(wf.ARMID())} },
		pagination.Ascending, r.URL.Query().Get(skipTokenParam), top)
	if err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidQueryParameterValue,
			"The value of query parameter '"+skipTokenParam+"' is invalid."))
		return
	}

	out := listResponse{Value: make([]workflowResponse, 0, len(page.Items))}
	for i := range page.Items {
		out.Value = append(out.Value, toResponse(&page.Items[i]))
	}

	if page.HasMore {
		out.NextLink = nextPageLink(r, page.NextPageToken)
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// parseTop reads $top. Absent means "no limit" (0); anything but a positive
// integer is a 400.
func parseTop(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get(topParam)
	if raw == "" {
		return 0, true
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidQueryParameterValue,
			"The value '"+raw+"' of query parameter '"+topParam+"' is invalid."))
		return 0, false
	}

	return n, true
}

// nextPageLink builds the absolute URL that continues a listing at token,
// preserving the request path and query (api-version and $top included).
// armlogic pagers GET this URL verbatim, so it must carry scheme and host: a
// server request URL has neither.
func nextPageLink(r *http.Request, token string) string {
	next := *r.URL
	next.Host = r.Host

	next.Scheme = "http"
	if r.TLS != nil {
		next.Scheme = "https"
	}

	q := next.Query()
	q.Set(skipTokenParam, token)
	next.RawQuery = q.Encode()

	return next.String()
}

// writeErr maps a store error onto the ARM error envelope. A definition that is
// not a JSON object is Azure's InvalidRequestContent and a changed location is
// InvalidResourceLocation; everything else takes the shared cerrors mapping.
func writeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, driver.ErrInvalidDefinition) {
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonInvalidRequestContent))
		return
	}

	if errors.Is(err, driver.ErrLocationMismatch) {
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonInvalidResourceLocation))
		return
	}

	azurearm.WriteCErr(w, err)
}

// decodeOptionalJSON reads a request body that may be empty. It returns a nil
// request for an empty (or whitespace-only) body, and writes a 400 and returns
// false on malformed JSON.
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request) (*workflowRequest, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, azurearm.MaxBodyBytes))
	if err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, err.Error()))
		return nil, false
	}

	if len(bytes.TrimSpace(body)) == 0 {
		return nil, true
	}

	var req workflowRequest
	if err := json.Unmarshal(body, &req); err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, err.Error()))
		return nil, false
	}

	return &req, true
}
