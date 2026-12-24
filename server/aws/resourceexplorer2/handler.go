// Package resourceexplorer2 serves the AWS Resource Explorer 2 REST-JSON
// protocol against a driver.ResourceExplorer2. It only translates between the
// wire format and the driver; state and behavior live in
// providers/aws/resourceexplorer2.
package resourceexplorer2

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const (
	tagsPathPrefix = "/tags/"
	arnPrefix      = "arn:aws:resource-explorer-2:"
	exInternal     = "InternalServerException"
)

// ResourceLister is the inventory a cross-Region aggregator can substitute for
// the per-Region discovery engine.
type ResourceLister = driver.Inventory

// Handler serves Resource Explorer 2 REST-JSON requests.
type Handler struct {
	svc    driver.ResourceExplorer2
	routes map[string]http.HandlerFunc
}

// New returns a Resource Explorer 2 handler for svc.
func New(svc driver.ResourceExplorer2) *Handler {
	h := &Handler{svc: svc}

	// Every operation but the tagging ones is a POST to a fixed path. Matching
	// the exact paths keeps the handler from shadowing S3's REST catch-all.
	h.routes = map[string]http.HandlerFunc{
		"/AssociateDefaultView":                h.associateDefaultView,
		"/BatchGetView":                        h.batchGetView,
		"/CreateIndex":                         h.createIndex,
		"/CreateResourceExplorerSetup":         h.createSetup,
		"/CreateView":                          h.createView,
		"/DeleteIndex":                         h.deleteIndex,
		"/DeleteResourceExplorerSetup":         h.deleteSetup,
		"/DeleteView":                          h.deleteView,
		"/DisassociateDefaultView":             h.disassociateDefaultView,
		"/GetAccountLevelServiceConfiguration": h.getAccountConfiguration,
		"/GetDefaultView":                      h.getDefaultView,
		"/GetIndex":                            h.getIndex,
		"/GetManagedView":                      h.getManagedView,
		"/GetResourceExplorerSetup":            h.getSetup,
		"/GetServiceIndex":                     h.getServiceIndex,
		"/GetServiceView":                      h.getServiceView,
		"/GetView":                             h.getView,
		"/ListIndexes":                         h.listIndexes,
		"/ListIndexesForMembers":               h.listIndexesForMembers,
		"/ListManagedViews":                    h.listManagedViews,
		"/ListResources":                       h.listResources,
		"/ListServiceIndexes":                  h.listServiceIndexes,
		"/ListServiceViews":                    h.listServiceViews,
		"/ListStreamingAccessForServices":      h.listStreamingAccess,
		"/ListSupportedResourceTypes":          h.listSupportedResourceTypes,
		"/ListViews":                           h.listViews,
		"/Search":                              h.search,
		"/UpdateIndexType":                     h.updateIndexType,
		"/UpdateView":                          h.updateView,
	}

	return h
}

// Matches claims the operations' fixed POST paths and /tags/{ResourceArn} for
// Resource Explorer ARNs.
func (h *Handler) Matches(r *http.Request) bool {
	if isTagsRequest(r) {
		return true
	}

	_, ok := h.routes[r.URL.Path]

	return ok && r.Method == http.MethodPost
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isTagsRequest(r) {
		h.serveTags(w, r)
		return
	}

	if serve, ok := h.routes[r.URL.Path]; ok {
		serve(w, r)
		return
	}

	wire.WriteJSONError(w, http.StatusNotFound, driver.ExNotFound, "unknown path: "+r.URL.Path)
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return "resource-explorer-2" }

// isTagsRequest reports whether r targets /tags/{ResourceArn} for a Resource
// Explorer ARN. The path is shared with other REST services, so only this
// service's ARNs are claimed.
func isTagsRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodDelete {
		return false
	}

	return strings.HasPrefix(tagsARN(r), arnPrefix)
}

func tagsARN(r *http.Request) string {
	raw, ok := strings.CutPrefix(r.URL.EscapedPath(), tagsPathPrefix)
	if !ok {
		return ""
	}

	arn, err := url.PathUnescape(raw)
	if err != nil {
		return ""
	}

	return arn
}

// serveTags handles TagResource (POST), UntagResource (DELETE) and
// ListTagsForResource (GET) on /tags/{ResourceArn}.
func (h *Handler) serveTags(w http.ResponseWriter, r *http.Request) {
	arn := tagsARN(r)

	switch r.Method {
	case http.MethodGet:
		tags, err := h.svc.ListTagsForResource(r.Context(), arn)
		reply(w, tagsBody{Tags: nonNilTags(tags)}, err)
	case http.MethodPost:
		var req tagsBody
		if decode(w, r, &req) {
			reply(w, struct{}{}, h.svc.TagResource(r.Context(), arn, req.Tags))
		}
	default:
		reply(w, struct{}{}, h.svc.UntagResource(r.Context(), arn, r.URL.Query()["tagKeys"]))
	}
}

// decode reads a JSON body into v. An empty body leaves v as it is: operations
// without required members may be sent without one.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		wire.WriteJSONError(w, http.StatusBadRequest, driver.ExValidation, "invalid JSON: "+err.Error())
		return false
	}

	return true
}

// reply writes body, or err when it is set.
func reply(w http.ResponseWriter, body any, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, body)
}

func writeErr(w http.ResponseWriter, err error) {
	name := exInternal

	var apiErr *driver.APIError
	if errors.As(err, &apiErr) {
		name = apiErr.Exception
	}

	wire.WriteJSONError(w, statusOf(name), name, cerrors.Message(err))
}

func statusOf(exception string) int {
	switch exception {
	case driver.ExValidation:
		return http.StatusBadRequest
	case driver.ExUnauthorized:
		return http.StatusUnauthorized
	case driver.ExAccessDenied:
		return http.StatusForbidden
	case driver.ExNotFound:
		return http.StatusNotFound
	case driver.ExConflict:
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}
