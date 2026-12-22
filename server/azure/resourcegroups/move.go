package resourcegroups

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// Move support: POST .../resourceGroups/{rg}/moveResources and
// .../validateMoveResources, see
// https://learn.microsoft.com/en-us/rest/api/resources/resources/move-resources
//
// Both answer 202 with a Location the SDK polls; the poll ends in 204 when the
// move (or its validation) succeeded and in 409 with the error otherwise. A
// body that is malformed or names a group that does not exist is rejected up
// front, before any operation exists.
//
// A move is carried out through the ARM router the caller used, so it works for
// every resource type the emulator serves without a per-service hook, and the
// lock and authentication gates apply: for each resource the handler reads it,
// deletes it, then creates it under the target group. Only top-level
// resources can be moved, as in ARM; a resource that cannot be read back and
// recreated through its own endpoints cannot be moved.

const (
	// maxMoveResources is ARM's per-request limit.
	maxMoveResources = 800

	codeMoveValidation  = "ResourceMoveProviderValidationFailed"
	codeInvalidResource = "InvalidResourceId"
	codeResNotFound     = "ResourceNotFound"
	codeResConflict     = "Conflict"
	codeInvalidContent  = "InvalidRequestContent"
	codeNotImplemented  = "NotImplemented"
	moveOperationAPIVer = "2018-02-01"

	// providerPathParts is the segment count of a top-level resource id below
	// the resource group: providers/{namespace}/{type}/{name}.
	providerPathParts = 4
	// moveIDParts is the segment count of the id prefix up to and including the
	// "providers" segment of /subscriptions/{s}/resourceGroups/{g}/providers.
	moveIDParts = 5
)

// readOnlyFields are dropped from a resource body before it is recreated.
func readOnlyFields() []string {
	return strings.Fields("id name type systemData etag")
}

type moveRequest struct {
	Resources           []string `json:"resources"`
	TargetResourceGroup string   `json:"targetResourceGroup"`
}

// resourceRef is a parsed top-level resource id.
type resourceRef struct {
	sub, group string
	// rest is "{namespace}/{type}/{name}" with the caller's spelling.
	rest string
}

// parseResourceID splits id into its subscription, resource group and provider
// path. ok is false when id is not a resource id.
func parseResourceID(id string) (ref resourceRef, child, ok bool) {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	if len(parts) < moveIDParts+providerPathParts-1 ||
		!strings.EqualFold(parts[0], "subscriptions") ||
		!strings.EqualFold(parts[2], "resourcegroups") ||
		!strings.EqualFold(parts[4], "providers") {
		return resourceRef{}, false, false
	}

	rest := parts[moveIDParts:]

	return resourceRef{sub: parts[1], group: parts[3], rest: strings.Join(rest, "/")},
		len(rest) != providerPathParts-1, true
}

// parseGroupID splits /subscriptions/{sub}/resourceGroups/{name}.
func parseGroupID(id string) (sub, name string, ok bool) {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	if len(parts) != partsGroup || !strings.EqualFold(parts[0], "subscriptions") ||
		!strings.EqualFold(parts[2], "resourcegroups") {
		return "", "", false
	}

	return parts[1], parts[3], true
}

// SetRouter installs the ARM router that a move reads and recreates resources
// through. Without one a move request answers 501.
func (h *Handler) SetRouter(router http.Handler) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.router = router
}

func (h *Handler) serveMove(w http.ResponseWriter, r *http.Request, sub, group string, validateOnly bool) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "POST required")
		return
	}

	h.mu.RLock()
	router := h.router
	h.mu.RUnlock()

	if router == nil {
		azurearm.WriteError(w, http.StatusNotImplemented, codeNotImplemented, "resource moves need the ARM router")
		return
	}

	var req moveRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	tsub, tgroup, ok := h.checkMoveRequest(w, sub, group, &req)
	if !ok {
		return
	}

	m := &mover{h: h, r: r, router: router, sub: sub, group: group, tsub: tsub, tgroup: tgroup}

	op := operation{status: http.StatusNoContent}
	if code, msg := m.run(req.Resources, validateOnly); code != "" {
		op.code, op.message = code, msg
	}

	id := newOpID()
	h.recordOp(sub, id, op)

	w.Header().Set("Location", absoluteURL(r, "/subscriptions/"+sub+"/operationresults/"+id+"?api-version="+moveOperationAPIVer))
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusAccepted)
}

// checkMoveRequest rejects a request that ARM refuses before it starts an
// operation, writing the error. It returns the target group's subscription and
// name.
func (h *Handler) checkMoveRequest(w http.ResponseWriter, sub, group string, req *moveRequest) (tsub, tgroup string, ok bool) {
	if !h.store.Exists(sub, group) {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceGroupNotFound",
			"Resource group '"+group+"' could not be found.")

		return "", "", false
	}

	if len(req.Resources) == 0 {
		azurearm.WriteError(w, http.StatusBadRequest, codeInvalidContent,
			"The request content is invalid: the resources to move must not be empty.")

		return "", "", false
	}

	if len(req.Resources) > maxMoveResources {
		azurearm.WriteError(w, http.StatusBadRequest, codeInvalidContent,
			"The request content is invalid: a move request can name at most "+strconv.Itoa(maxMoveResources)+" resources.")

		return "", "", false
	}

	tsub, tgroup, valid := parseGroupID(req.TargetResourceGroup)
	if !valid {
		azurearm.WriteError(w, http.StatusBadRequest, codeInvalidContent,
			"The request content is invalid: '"+req.TargetResourceGroup+"' is not a resource group id.")

		return "", "", false
	}

	if !h.store.Exists(tsub, tgroup) {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceGroupNotFound",
			"Resource group '"+tgroup+"' could not be found.")

		return "", "", false
	}

	return tsub, tgroup, true
}

// mover carries out one move request.
type mover struct {
	h            *Handler
	r            *http.Request
	router       http.Handler
	sub, group   string
	tsub, tgroup string
}

type plannedMove struct {
	source, target string
}

// run validates every resource and, unless validateOnly, moves them. It returns
// the error code and message of the first failure, or "" on success.
func (m *mover) run(ids []string, validateOnly bool) (code, msg string) {
	plan := make([]plannedMove, 0, len(ids))

	for _, id := range ids {
		pm, code, msg := m.validate(id)
		if code != "" {
			return code, msg
		}

		plan = append(plan, pm)
	}

	if validateOnly {
		return "", ""
	}

	for _, pm := range plan {
		if code, msg := m.move(pm); code != "" {
			return code, msg
		}
	}

	return "", ""
}

// validate checks one resource id and returns the move it implies. A non-empty
// code is the ARM error code of the first problem found.
func (m *mover) validate(id string) (pm plannedMove, code, msg string) {
	ref, child, ok := parseResourceID(id)

	switch {
	case !ok:
		return plannedMove{}, codeInvalidResource, "The resource id '" + id + "' is not a valid resource id."
	case !strings.EqualFold(ref.sub, m.sub) || !strings.EqualFold(ref.group, m.group):
		return plannedMove{}, codeMoveValidation,
			"The resource '" + id + "' is not in the source resource group '" + m.group + "'. " +
				"All resources of a move must be in the same source resource group."
	case child:
		return plannedMove{}, codeMoveValidation, "The resource '" + id + "' is a child resource and cannot be moved on its own. " +
			"Move its parent resource instead."
	case strings.EqualFold(m.sub, m.tsub) && strings.EqualFold(m.group, m.tgroup):
		return plannedMove{}, codeMoveValidation, "The source and target resource groups must be different."
	case !movable(ref.rest):
		return plannedMove{}, codeMoveValidation,
			"Resource move is not supported for resource types '" + typeOf(ref.rest) + "'."
	}

	pm = plannedMove{
		source: id,
		target: "/subscriptions/" + m.tsub + "/resourceGroups/" + m.tgroup + "/providers/" + ref.rest,
	}

	rec := m.call(http.MethodGet, pm.source, nil)
	if rec.Code != http.StatusOK {
		return plannedMove{}, codeResNotFound, "The Resource '" + typeOf(ref.rest) + "/" + nameOf(ref.rest) +
			"' under resource group '" + m.group + "' was not found."
	}

	if attached(rec.Body.Bytes()) {
		return plannedMove{}, codeMoveValidation,
			"The resource '" + id + "' is attached to another resource. Move the resource it is attached to instead."
	}

	if rec := m.call(http.MethodGet, pm.target, nil); rec.Code == http.StatusOK {
		return plannedMove{}, codeResConflict, "The resource '" + pm.target + "' already exists in the target resource group."
	}

	return pm, "", ""
}

// movableTypes are the resource types whose whole state is the ARM body the
// emulator serves, so a read, delete and recreate under the target group keeps
// them intact. A type that holds data or secrets the body does not carry (a
// storage account's blobs, a vault's secrets) or whose children live in
// separate resources cannot be moved without losing them, so it is refused
// rather than moved lossily.
func movableTypes() []string {
	return strings.Fields("microsoft.network/networksecuritygroups microsoft.network/routetables " +
		"microsoft.network/publicipaddresses microsoft.network/applicationsecuritygroups " +
		"microsoft.compute/disks microsoft.compute/snapshots microsoft.compute/images " +
		"microsoft.compute/availabilitysets microsoft.compute/proximityplacementgroups")
}

func movable(rest string) bool {
	return slices.Contains(movableTypes(), strings.ToLower(typeOf(rest)))
}

// typeOf and nameOf split "{namespace}/{type}/{name}".
func typeOf(rest string) string {
	i := strings.LastIndex(rest, "/")
	if i < 0 {
		return rest
	}

	return rest[:i]
}

func nameOf(rest string) string { return rest[strings.LastIndex(rest, "/")+1:] }

// attached reports whether a resource body says another resource owns it.
func attached(body []byte) bool {
	var b struct {
		ManagedBy string `json:"managedBy"`
	}

	return json.Unmarshal(body, &b) == nil && b.ManagedBy != ""
}

// move deletes one resource and recreates it under the target group. A failure
// to create the copy puts the original back.
func (m *mover) move(pm plannedMove) (code, msg string) {
	rec := m.call(http.MethodGet, pm.source, nil)
	if rec.Code != http.StatusOK {
		return codeMoveValidation, "The resource '" + pm.source + "' could not be read."
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		return codeMoveValidation, "The resource '" + pm.source + "' returned an unreadable body."
	}

	for _, k := range readOnlyFields() {
		delete(body, k)
	}

	payload, _ := json.Marshal(body)

	// The original goes first: names that are unique across the subscription
	// (storage accounts, for one) refuse a second copy in another group.
	if del := m.call(http.MethodDelete, pm.source, nil); !isSuccess(del.Code) && del.Code != http.StatusNotFound {
		return errorOf(del, "The resource '"+pm.source+"' could not be removed from the source resource group.")
	}

	if put := m.call(http.MethodPut, pm.target, payload); !isSuccess(put.Code) {
		// Put the original back, so a failed move leaves the resource where it was.
		m.call(http.MethodPut, pm.source, payload)

		return errorOf(put, "The resource '"+pm.source+"' could not be created in the target resource group.")
	}

	return "", ""
}

func isSuccess(code int) bool { return code >= http.StatusOK && code < http.StatusMultipleChoices }

// errorOf reads the ARM error out of a recorded response, falling back to
// fallback when the body carries none.
func errorOf(rec *httptest.ResponseRecorder, fallback string) (code, msg string) {
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}

	if json.Unmarshal(rec.Body.Bytes(), &env) == nil && env.Error.Code != "" {
		return env.Error.Code, env.Error.Message
	}

	return codeMoveValidation, fallback
}

// call sends method to id through the router, keeping the caller's host and
// credentials.
func (m *mover) call(method, id string, body []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()

	req := m.r.Clone(m.r.Context())
	req.Method = method
	req.URL.Path = id
	req.URL.RawPath = ""
	req.URL.RawQuery = url.Values{"api-version": {apiVersionOf(m.r)}}.Encode()
	req.RequestURI = ""
	req.Body = http.NoBody
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Del("If-Match")
	req.Header.Del("If-None-Match")

	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
	}

	m.router.ServeHTTP(rec, req)

	return rec
}

func apiVersionOf(r *http.Request) string {
	if v := r.URL.Query().Get("api-version"); v != "" {
		return v
	}

	return templateAPIVersion
}
