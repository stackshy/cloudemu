// Package tags serves the Azure Tags resource-provider API
// (Microsoft.Resources/tags/default): the scope-level tag set an armresources
// TagsClient manages through CreateOrUpdateAtScope / GetAtScope / UpdateAtScope
// / DeleteAtScope.
//
// The tag set is addressed by an opaque {scope} prefix: a subscription
// (subscriptions/{sub}), a resource group or any resource id, followed by the
// fixed suffix /providers/Microsoft.Resources/tags/default. As in real ARM, the
// tags at a resource-group or resource scope are that resource's own tags: the
// handler reads them with a GET of the resource and writes them with a tags
// PATCH, through the ARM router (SetRouter), so the resource's GET and the Tags
// API always agree and locks apply. Subscription tag sets have no resource
// behind them in the emulator and live in the persisted
// providers/azure/tagsatscope store, which also owns the Merge/Replace/Delete
// rules.
//
// Every operation is synchronous and answers HTTP 200, matching the armresources
// TagsClient, which treats any non-200 as an error (DeleteAtScope included).
package tags

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/stackshy/cloudemu/v2/providers/azure/tagsatscope"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	armscope "github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// pathSuffix is the fixed tail every tags-at-scope URL carries. The scope is
	// whatever precedes it.
	pathSuffix = "/providers/Microsoft.Resources/tags/default"
	// resourceName and resourceType populate the ARM response envelope.
	resourceName = "default"
	resourceType = "Microsoft.Resources/tags"
)

// Handler serves Microsoft.Resources/tags/default requests. Resource-group and
// resource scopes go to the resource itself through router, in the order store
// gives them; subscription scopes use store.
type Handler struct {
	store  Store
	router http.Handler
}

// Store is the tags-at-scope store the handler reads and writes. The
// provider's *tagsatscope.API satisfies it.
type Store interface {
	Get(scope string) map[string]string
	Apply(ctx context.Context, scope string, op tagsatscope.Op, tags map[string]string) map[string]string
	ApplyToResource(
		ctx context.Context, scope string, op tagsatscope.Op, tags map[string]string, res tagsatscope.ResourceTags,
	) (map[string]string, error)
	Delete(scope string)
	PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error
	MoveTree(mv armscope.Move)
	EvictTree(id string)
}

// New returns a tags-at-scope handler over store. A nil store gives the handler
// a private one.
func New(store Store) *Handler {
	if store == nil {
		store = tagsatscope.New()
	}

	return &Handler{store: store}
}

// SetRouter installs the ARM router the handler reads and writes resource and
// resource-group tags through. Without one, every scope uses the store.
func (h *Handler) SetRouter(router http.Handler) {
	h.router = router
}

// PurgeResourceGroup drops the tag sets at and under subscription/
// resourceGroup, backing the resource-group cascade delete.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	return h.store.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

// EvictTree drops the tag sets at and under a deleted ARM id.
func (h *Handler) EvictTree(id string) {
	h.store.EvictTree(id)
}

// MoveTree re-keys the tag sets of a resource that moved to another group.
func (h *Handler) MoveTree(mv armscope.Move) {
	h.store.MoveTree(mv)
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims reports whether r targets a tags-at-scope URL. The suffix is matched
// case-insensitively (SDK URL templates and hand-written tooling differ in
// casing) and is disjoint from every other Azure handler, so registration order
// is unconstrained.
func (*Handler) claims(r *http.Request) bool {
	_, ok := scopeOf(r.URL.Path)

	return ok
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes("Microsoft.Resources", h.claims, "tags")
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	scope, ok := scopeOf(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "NotFound", "not a tags-at-scope path")
		return
	}

	if err := tagsatscope.CheckScope(scope); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	change, ok := decodeChange(w, r)
	if !ok {
		return
	}

	if h.router != nil && isResourceScope(scope) {
		h.serveResource(w, r, scope, change)
		return
	}

	h.serveStored(w, r, scope, change)
}

// tagChange is what a PUT, PATCH or DELETE does to a tag set.
type tagChange struct {
	op   tagsatscope.Op
	tags map[string]string
}

// decodeChange reads the change a request makes: nil for a GET, Replace with
// the body's set for a PUT (CreateOrUpdateAtScope), the body's operation for a
// PATCH (UpdateAtScope) and Replace with nothing for a DELETE (DeleteAtScope).
// ok is false when the request was rejected (the error is already written).
func decodeChange(w http.ResponseWriter, r *http.Request) (*tagChange, bool) {
	switch r.Method {
	case http.MethodGet:
		return nil, true
	case http.MethodPut:
		var body tagsBody
		if !azurearm.DecodeJSON(w, r, &body) {
			return nil, false
		}

		return &tagChange{op: tagsatscope.OpReplace, tags: body.Properties.Tags}, true
	case http.MethodPatch:
		var body tagsPatchBody
		if !azurearm.DecodeJSON(w, r, &body) {
			return nil, false
		}

		op, err := tagsatscope.ParseOp(body.Operation)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return nil, false
		}

		return &tagChange{op: op, tags: body.Properties.Tags}, true
	case http.MethodDelete:
		return &tagChange{op: tagsatscope.OpReplace}, true
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return nil, false
	}
}

// serveStored answers a subscription scope from the store. An unknown scope
// has an empty set, as in real ARM, and a DELETE of one still answers 200.
func (h *Handler) serveStored(w http.ResponseWriter, r *http.Request, scope string, change *tagChange) {
	switch {
	case change == nil:
		azurearm.WriteJSON(w, http.StatusOK, response(scope, h.store.Get(scope)))
	case r.Method == http.MethodDelete:
		h.store.Delete(scope)
		w.WriteHeader(http.StatusOK)
	default:
		azurearm.WriteJSON(w, http.StatusOK, response(scope, h.store.Apply(r.Context(), scope, change.op, change.tags)))
	}
}

// response builds the ARM tags-at-scope envelope for scope with the given tags.
func response(scope string, tags map[string]string) tagsBody {
	if tags == nil {
		tags = map[string]string{}
	}

	return tagsBody{
		ID:         "/" + scope + pathSuffix,
		Name:       resourceName,
		Type:       resourceType,
		Properties: tagsProps{Tags: tags},
	}
}

// scopeOf extracts the {scope} prefix from a tags-at-scope path, or ok=false
// when urlPath is not a tags-at-scope URL. The scope is normalized (no leading
// or trailing slash) so the same scope keys identically regardless of how the
// caller formatted it.
func scopeOf(urlPath string) (scope string, ok bool) {
	trimmed := strings.TrimRight(urlPath, "/")

	idx := lastIndexFold(trimmed, pathSuffix)
	if idx < 0 || idx+len(pathSuffix) != len(trimmed) {
		return "", false
	}

	scope = strings.Trim(trimmed[:idx], "/")
	if scope == "" {
		return "", false
	}

	return scope, true
}

// lastIndexFold is strings.LastIndex with case-insensitive matching of substr.
func lastIndexFold(s, substr string) int {
	for i := len(s) - len(substr); i >= 0; i-- {
		if strings.EqualFold(s[i:i+len(substr)], substr) {
			return i
		}
	}

	return -1
}

// isResourceScope reports whether scope is a resource group or a resource in
// one (subscriptions/{sub}/resourceGroups/{rg}[/...]).
func isResourceScope(scope string) bool {
	parts := strings.Split(scope, "/")

	return len(parts) >= 4 && strings.EqualFold(parts[0], "subscriptions") && strings.EqualFold(parts[2], "resourcegroups")
}

// serveResource applies a tags request to the resource at scope: GET reads its
// tags, PUT/PATCH/DELETE change them through the store's ApplyToResource. A
// failure on the resource (404 for a missing one, 409 for a locked one) is
// returned as the resource answered it.
func (h *Handler) serveResource(w http.ResponseWriter, r *http.Request, scope string, change *tagChange) {
	var (
		res  = routedResource{router: h.router, req: r, scope: scope}
		tags map[string]string
		err  error
	)

	if change == nil {
		tags, err = res.Tags(r.Context())
	} else {
		tags, err = h.store.ApplyToResource(r.Context(), scope, change.op, change.tags, res)
	}

	var failed *resourceError

	switch {
	case errors.As(err, &failed):
		passThrough(w, failed.rec)
	case err != nil:
		azurearm.WriteCErr(w, err)
	case r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusOK)
	default:
		azurearm.WriteJSON(w, http.StatusOK, response(scope, tags))
	}
}

// resourceError is a request the resource at a scope refused.
type resourceError struct {
	rec *httptest.ResponseRecorder
}

func (e *resourceError) Error() string {
	return "resource answered " + http.StatusText(e.rec.Code)
}

// routedResource is the resource at scope, reached through the ARM router on
// behalf of req.
type routedResource struct {
	router http.Handler
	req    *http.Request
	scope  string
}

var _ tagsatscope.ResourceTags = routedResource{}

// Tags reads the resource and returns its tags.
func (t routedResource) Tags(ctx context.Context) (map[string]string, error) {
	rec := t.call(ctx, http.MethodGet, nil)
	if rec.Code != http.StatusOK {
		return nil, &resourceError{rec: rec}
	}

	return tagsIn(rec.Body.Bytes()), nil
}

// SetTags replaces the resource's tags with a tags PATCH.
func (t routedResource) SetTags(ctx context.Context, tags map[string]string) error {
	body, err := json.Marshal(map[string]any{"tags": tags})
	if err != nil {
		return err
	}

	if rec := t.call(ctx, http.MethodPatch, body); rec.Code >= http.StatusMultipleChoices {
		return &resourceError{rec: rec}
	}

	return nil
}

// call sends method to the resource, keeping the caller's query (api-version),
// host and credentials.
func (t routedResource) call(ctx context.Context, method string, body []byte) *httptest.ResponseRecorder {
	req := t.req.Clone(ctx)
	req.Method = method
	req.URL.Path = "/" + t.scope
	req.URL.RawPath = ""
	req.RequestURI = ""
	req.Body = http.NoBody
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "application/json")

	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
	}

	rec := httptest.NewRecorder()
	t.router.ServeHTTP(rec, req)

	return rec
}

// tagsIn reads the top-level tags of an ARM resource body.
func tagsIn(body []byte) map[string]string {
	var res struct {
		Tags map[string]string `json:"tags"`
	}

	_ = json.Unmarshal(body, &res)

	return res.Tags
}

// passThrough answers with the resource's failure: its status and its ARM error
// code and message, re-encoded as a fresh ARM error rather than relayed bytes.
func passThrough(w http.ResponseWriter, rec *httptest.ResponseRecorder) {
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}

	_ = json.Unmarshal(rec.Body.Bytes(), &env)

	if env.Error.Code == "" {
		env.Error.Code = http.StatusText(rec.Code)
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	azurearm.WriteError(w, rec.Code, env.Error.Code, env.Error.Message)
}
