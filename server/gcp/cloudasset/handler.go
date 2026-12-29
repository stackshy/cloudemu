package cloudasset

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// Path prefix shared by every Cloud Asset operation.
const apiPrefix = "/v1/"

// Custom-method names that may appear after a colon in the URL, e.g.,
// /v1/projects/X:searchAllResources.
const (
	methodSearchAllResources    = "searchAllResources"
	methodSearchAllIamPolicies  = "searchAllIamPolicies"
	methodExportAssets          = "exportAssets"
	methodBatchGetAssetsHistory = "batchGetAssetsHistory"
)

// Body size cap for any JSON request; matches the firestore handler.
const maxBodyBytes = 5 << 20

// Custom-method dispatch table. Immutable; declared as a package-level
// var because Go does not allow const maps.
//
//nolint:gochecknoglobals // immutable lookup set.
var customMethods = map[string]struct{}{
	methodSearchAllResources:    {},
	methodSearchAllIamPolicies:  {},
	methodExportAssets:          {},
	methodBatchGetAssetsHistory: {},
}

// Handler serves Cloud Asset Inventory v1 REST requests.
type Handler struct {
	engine    *resourcediscovery.Engine
	projectID string
	// clock stamps the readTime of a list and the window of a history.
	clock config.Clock

	assets driver.CloudAsset // feeds and exports
}

// New returns a Cloud Asset handler over assets (feeds and exports) and engine
// (search, list and history). projectID is used for asset scoping; if empty,
// the engine's own AccountID (which holds the GCP project ID for GCP engines)
// is used so callers don't have to repeat it. clock stamps read times.
func New(engine *resourcediscovery.Engine, assets driver.CloudAsset, projectID string, clock config.Clock) *Handler {
	if projectID == "" && engine != nil {
		projectID = engine.AccountID()
	}

	return &Handler{engine: engine, projectID: projectID, clock: clock, assets: assets}
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "cloudasset"

// claims accepts paths that are unambiguously Cloud Asset. We match narrowly to
// avoid shadowing other GCP REST handlers (firestore claims /v1/projects/
// broadly).
func (*Handler) claims(r *http.Request) bool {
	p := r.URL.Path
	if !strings.HasPrefix(p, apiPrefix) {
		return false
	}

	// Custom methods (colon syntax): /v1/{scope}:method.
	if i := strings.LastIndexByte(p, ':'); i > len(apiPrefix) {
		if _, ok := customMethods[p[i+1:]]; ok {
			return true
		}
	}

	// /v1/{parent}/assets or /v1/{parent}/feeds[/{id}]
	return pathHasSegment(p, "assets") || pathHasSegment(p, "feeds")
}

// Routes declares the assets, the feeds and the custom methods on a scope.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, sharedpath.Routes(serviceLabel, h.claims,
		apiPrefix+"{scopeType}/{scope}",
		apiPrefix+"{scopeType}/{scope}/assets/**",
		apiPrefix+"{scopeType}/{scope}/feeds/**",
	))
}

func pathHasSegment(p, seg string) bool {
	for _, part := range strings.Split(p, "/") {
		if part == seg {
			return true
		}
	}

	return false
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path

	if i := strings.LastIndexByte(p, ':'); i > len(apiPrefix) {
		method := p[i+1:]
		scope := stripAPIPrefix(p[:i])
		h.serveCustomMethod(w, r, scope, method)

		return
	}

	if endsWith, parent := segmentSuffix(p, "/assets"); endsWith {
		h.listAssets(w, r, stripAPIPrefix(parent))
		return
	}

	if endsWith, parent := segmentSuffix(p, "/feeds"); endsWith {
		h.serveFeedsCollection(w, r, stripAPIPrefix(parent))
		return
	}

	// /v1/{parent}/feeds/{id}: derive the canonical feed name without /v1/.
	if before, id, ok := segmentBeforeLast(p, "/feeds/"); ok {
		if strings.ContainsRune(id, '/') {
			writeError(w, http.StatusNotFound, "NOT_FOUND",
				"feed id cannot contain '/': "+id)

			return
		}

		h.serveFeedItem(w, r, stripAPIPrefix(before)+"/feeds/"+id)

		return
	}

	writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown Cloud Asset path: "+p)
}

// stripAPIPrefix removes the leading "/v1/" so derived names match the
// canonical GCP shape (projects/X/feeds/Y, not /v1/projects/X/feeds/Y).
func stripAPIPrefix(p string) string {
	return strings.TrimPrefix(p, apiPrefix)
}

// expectedMethod returns the HTTP method the real Cloud Asset API uses for
// each custom method. Search and history are GETs; export is a POST
// long-running operation.
func expectedMethod(method string) string {
	if method == methodExportAssets {
		return http.MethodPost
	}

	return http.MethodGet
}

func (h *Handler) serveCustomMethod(w http.ResponseWriter, r *http.Request, scope, method string) {
	if want := expectedMethod(method); r.Method != want {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED",
			want+" required for "+method)

		return
	}

	switch method {
	case methodSearchAllResources:
		h.searchAllResources(w, r, scope)
	case methodSearchAllIamPolicies:
		h.searchAllIamPolicies(w, r, scope)
	case methodExportAssets:
		h.exportAssets(w, r, scope)
	case methodBatchGetAssetsHistory:
		h.batchGetAssetsHistory(w, r, scope)
	default:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown method: "+method)
	}
}

// ----- searchAllResources -----

func (h *Handler) searchAllResources(w http.ResponseWriter, r *http.Request, scope string) {
	// Real Cloud Asset takes filter as a query param OR body field. Support
	// both; body wins if both supplied.
	body := readJSONBody(r)

	filter := r.URL.Query().Get("query")
	if v, ok := body["query"].(string); ok && v != "" {
		filter = v
	}

	pageSize := intParam(r, body, "pageSize")
	assetTypes := searchAssetTypes(r, body)

	match, err := h.searchMatcher(r.Context(), filter, scope, assetTypes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}

	results, err := userLabels(h.engine.List(r.Context(), resourcediscovery.Query{}))
	if err != nil {
		writeCErr(w, err)
		return
	}

	out := filterResults(h.formatSearchResults(results, scope, assetTypes), match)

	// Offset-based pagination: pageToken carries the next start index.
	start := decodePageToken(strParam(r, body, "pageToken"))
	if start > len(out) {
		start = len(out)
	}

	page := out[start:]

	resp := map[string]any{}

	if pageSize > 0 && pageSize < len(page) {
		page = page[:pageSize]
		resp["nextPageToken"] = encodePageToken(start + pageSize)
	}

	resp["results"] = page

	writeJSON(w, http.StatusOK, resp)
}

// searchAssetTypes collects the assetTypes filter from repeated query params or
// a body array.
func searchAssetTypes(r *http.Request, body map[string]any) []string {
	if v := r.URL.Query()["assetTypes"]; len(v) > 0 {
		return v
	}

	raw, ok := body["assetTypes"].([]any)
	if !ok {
		return nil
	}

	out := make([]string, 0, len(raw))

	for _, x := range raw {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}

	return out
}

// matchesAssetTypes reports whether the result's assetType is in the filter
// (empty filter matches everything).
func matchesAssetTypes(assetType any, filter []string) bool {
	if len(filter) == 0 {
		return true
	}

	at, _ := assetType.(string)
	for _, f := range filter {
		if f == at {
			return true
		}
	}

	return false
}

// ----- searchAllIamPolicies -----

func (*Handler) searchAllIamPolicies(w http.ResponseWriter, _ *http.Request, _ string) {
	// IAM policy walking is out of scope for Phase 4. The engine doesn't
	// expose iam driver state. Return empty so callers can probe the API
	// without erroring out.
	writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
}

// ----- batchGetAssetsHistory -----

func (h *Handler) batchGetAssetsHistory(w http.ResponseWriter, r *http.Request, _ string) {
	body := readJSONBody(r)

	parsed := parseFilter(strOrEmpty(body["filter"]))
	if parsed.ForceEmpty {
		writeJSON(w, http.StatusOK, map[string]any{"assets": []any{}})
		return
	}

	results, err := userLabels(h.engine.List(r.Context(), parsed.Query))
	if err != nil {
		writeCErr(w, err)
		return
	}

	// Real API returns TemporalAsset entries with window timestamps; the
	// mock has no time-travel, so each asset gets a single window starting
	// at the read time.
	now := h.clock.Now().UTC().Format(time.RFC3339Nano)

	out := make([]map[string]any, 0, len(results))
	for i := range results {
		out = append(out, map[string]any{
			"window": map[string]any{"startTime": now, "endTime": now},
			"asset":  resourceToAsset(&results[i]),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"assets": out})
}

// ----- assets.list -----
//
// Real assets.list does not take a free-form filter expression. The SDK
// surfaces it as repeated assetTypes={...} query params plus pageSize.
// We honor assetTypes (any-of match) and ignore contentType / readTime
// since the mock has no time-travel or per-content-type projections.

func (h *Handler) listAssets(w http.ResponseWriter, r *http.Request, _ string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required for assets.list")
		return
	}

	assetTypes := r.URL.Query()["assetTypes"]
	pageSize := intParam(r, nil, "pageSize")

	allResults, err := h.collectAssetsForTypes(r.Context(), assetTypes)
	if err != nil {
		writeCErr(w, err)
		return
	}

	// Offset pagination: emit a nextPageToken when truncating so paged callers
	// don't silently miss the remainder.
	start := decodePageToken(r.URL.Query().Get("pageToken"))
	if start > len(allResults) {
		start = len(allResults)
	}

	page := allResults[start:]

	resp := map[string]any{"readTime": h.clock.Now().UTC().Format(time.RFC3339Nano)}

	if pageSize > 0 && pageSize < len(page) {
		page = page[:pageSize]
		resp["nextPageToken"] = encodePageToken(start + pageSize)
	}

	out := make([]map[string]any, 0, len(page))
	for i := range page {
		out = append(out, resourceToAsset(&page[i]))
	}

	resp["assets"] = out

	writeJSON(w, http.StatusOK, resp)
}

// collectAssetsForTypes runs one engine query per assetType filter and
// merges the results. If no assetTypes are supplied, returns the full
// inventory in a single query.
func (h *Handler) collectAssetsForTypes(ctx context.Context, assetTypes []string) ([]resourcediscovery.Resource, error) {
	if len(assetTypes) == 0 {
		return userLabels(h.engine.ListAll(ctx))
	}

	var all []resourcediscovery.Resource

	for _, at := range assetTypes {
		svc, typ := mapGCPAssetType(at)
		if svc == "" {
			continue
		}

		batch, err := userLabels(h.engine.List(ctx, resourcediscovery.Query{
			Services: []string{svc},
			Type:     typ,
		}))
		if err != nil {
			return nil, err
		}

		all = append(all, batch...)
	}

	return all, nil
}

// ----- helpers -----

// segmentSuffix reports whether p ends with the given /segment.
// Returns ok and the path before the suffix.
func segmentSuffix(p, suffix string) (ok bool, before string) {
	if !strings.HasSuffix(p, suffix) {
		return false, ""
	}

	return true, strings.TrimSuffix(p, suffix)
}

// segmentBeforeLast splits p around the LAST occurrence of marker.
// Returns the part before, the part after, and ok=true if found.
func segmentBeforeLast(p, marker string) (before, after string, ok bool) {
	i := strings.LastIndex(p, marker)
	if i < 0 {
		return "", "", false
	}

	return p[:i], p[i+len(marker):], true
}

func readJSONBody(r *http.Request) map[string]any {
	out := map[string]any{}
	if r.Body == nil {
		return out
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil || len(raw) == 0 {
		return out
	}

	_ = json.Unmarshal(raw, &out)

	return out
}

func strOrEmpty(v any) string {
	s, _ := v.(string)
	return s
}

func intParam(r *http.Request, body map[string]any, key string) int {
	if v, ok := body[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		}
	}

	if s := r.URL.Query().Get(key); s != "" {
		n, err := strconv.Atoi(s)
		if err == nil {
			return n
		}
	}

	return 0
}

func strParam(r *http.Request, body map[string]any, key string) string {
	if v, ok := body[key].(string); ok && v != "" {
		return v
	}

	return r.URL.Query().Get(key)
}

// encodePageToken/decodePageToken carry an offset as an opaque base64 token.
func encodePageToken(offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodePageToken(tok string) int {
	if tok == "" {
		return 0
	}

	b, err := base64.StdEncoding.DecodeString(tok)
	if err != nil {
		return 0
	}

	n, err := strconv.Atoi(string(b))
	if err != nil || n < 0 {
		return 0
	}

	return n
}

// scopeProject extracts the project id from a "projects/{p}" scope. It returns
// "" for folder/organization scopes (or a malformed scope), signaling the
// caller to fall back to the handler's default project.
func scopeProject(scope string) string {
	const prefix = "projects/"
	if !strings.HasPrefix(scope, prefix) {
		return ""
	}

	rest := strings.TrimPrefix(scope, prefix)
	if rest == "" || strings.ContainsRune(rest, '/') {
		return ""
	}

	return rest
}

// formatSearchResults rescopes each result to the queried scope's project and
// filters by assetType. Real Cloud Asset reports asset names under the
// requested scope, not a fixed default project.
func (h *Handler) formatSearchResults(
	results []resourcediscovery.Resource, scope string, assetTypes []string,
) []map[string]any {
	target := scopeProject(scope)
	arnProject := h.arnProject()

	displayProject := h.projectID
	if target != "" {
		displayProject = target
	}

	out := make([]map[string]any, 0, len(results))

	for i := range results {
		res := resourceToSearchResult(&results[i], arnProject, target, displayProject)
		if matchesAssetTypes(res["assetType"], assetTypes) {
			out = append(out, res)
		}
	}

	return out
}

// arnProject is the project id embedded in the engine's GCP self-links
// (idgen.GCPID uses the engine account id). It is the segment rescopeName must
// rewrite; it falls back to the handler's configured project.
func (h *Handler) arnProject() string {
	if h.engine != nil {
		if id := h.engine.AccountID(); id != "" {
			return id
		}
	}

	return h.projectID
}

// resourceToSearchResult formats one Resource for the searchAllResources
// response. GCP uses a "name" of //service/path. When target is a non-empty
// project distinct from the one embedded in the asset self-link (arnProject),
// the asset name is rescoped to it so results reflect the queried scope;
// displayProject is reported verbatim in the "project" field.
func resourceToSearchResult(r *resourcediscovery.Resource, arnProject, target, displayProject string) map[string]any {
	name := gcpResourceName(r)
	if target != "" && target != arnProject {
		name = strings.ReplaceAll(name, "projects/"+arnProject+"/", "projects/"+target+"/")
	}

	return map[string]any{
		"name":        name,
		"assetType":   portableToGCPAssetType(r.Service, r.Type),
		"project":     "projects/" + displayProject,
		"location":    r.Region,
		"displayName": r.ID,
		"labels":      labelsOrEmpty(r.Tags),
	}
}

// resourceToAsset formats one Resource for the exportAssets / batchGet
// response shape: { name, asset_type, resource: {...} }.
func resourceToAsset(r *resourcediscovery.Resource) map[string]any {
	return map[string]any{
		"name":      gcpResourceName(r),
		"assetType": portableToGCPAssetType(r.Service, r.Type),
		"resource": map[string]any{
			"version":              "v1",
			"discoveryDocumentUri": "",
			"discoveryName":        r.Type,
			"location":             r.Region,
			"data":                 map[string]any{"id": r.ID, "labels": labelsOrEmpty(r.Tags)},
		},
	}
}

// gcpResourceName builds the //service/path identifier GCP uses for assets.
// For most resources the engine's ARN is already a GCP self-link
// (projects/.../...), so prefix with the service host.
func gcpResourceName(r *resourcediscovery.Resource) string {
	host := portableServiceHost(r.Service)
	if !strings.HasPrefix(r.ARN, "//") {
		return "//" + host + "/" + r.ARN
	}

	return r.ARN
}

func portableServiceHost(service string) string {
	switch service {
	case portableCompute, portableNetworking:
		return gcpServiceCompute
	case portableStorage:
		return gcpServiceStorage
	case portableDatabase:
		return gcpServiceFirestore
	case portableServerless:
		return gcpServiceCloudFunctions
	default:
		return service + ".googleapis.com"
	}
}

// userLabels leaves only the labels a user set on the resources of an answer.
func userLabels(all []resourcediscovery.Resource, err error) ([]resourcediscovery.Resource, error) {
	for i := range all {
		all[i].Tags = resourcediscovery.StripInternalTags(all[i].Tags)
	}

	return all, err
}

func labelsOrEmpty(t map[string]string) map[string]string {
	if t == nil {
		return map[string]string{}
	}

	return t
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(v)
}

// writeError emits a googleapi-shaped error. The status code (e.g.
// ALREADY_EXISTS) is also prefixed onto the message so callers using
// substring matching against the SDK's error.Error() string can still
// recognize it. The googleapi error helper surfaces message, not status.
func writeError(w http.ResponseWriter, status int, code, msg string) {
	wire.NoteError(w, code, code+": "+msg)
	combined := code + ": " + msg
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    status,
			"status":  code,
			"message": combined,
		},
	})
}

func writeCErr(w http.ResponseWriter, err error) {
	e := gcprest.Errors().Resolve(err)
	writeError(w, e.HTTP, e.Status, cerrors.Message(err))
}

// Compile-time check the handler implements the dispatch interface.
var _ interface {
	Routes() []server.Route
	http.Handler
} = (*Handler)(nil)
