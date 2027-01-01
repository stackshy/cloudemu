// Package resourceexplorer2 serves the AWS Resource Explorer 2 REST-JSON
// protocol against a driver.ResourceExplorer. It only translates between the
// wire format and the driver.
package resourceexplorer2

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

// signingName is the SigV4 signing name of the service.
const signingName = "resource-explorer-2"

// Handler serves Resource Explorer 2 REST-JSON requests.
type Handler struct {
	rx     driver.ResourceExplorer
	routes map[string]http.HandlerFunc // by path
}

// New returns a Resource Explorer 2 handler over rx.
func New(rx driver.ResourceExplorer) *Handler {
	h := &Handler{rx: rx}

	// Every operation but the tagging ones is a POST to a fixed path. The
	// handler takes only these exact paths, so it never shadows S3.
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

// Routes declares the Resource Explorer REST API, one POST route per
// operation path. /tags is shared with other services, so a tag call is a
// predicate the router tries in declared order.
func (h *Handler) Routes() []server.Route {
	paths := slices.Sorted(maps.Keys(h.routes))
	routes := make([]server.Route, 0, len(paths)+1)

	for _, p := range paths {
		routes = append(routes, server.Route{
			Service:   signingName,
			Match:     server.Match{Template: p, Methods: []string{http.MethodPost}},
			Owns:      h.claimsRequest,
			Operation: strings.TrimPrefix(p, "/"),
		})
	}

	return server.WithCodec(awsjson.REST(errorTable()), append(routes, server.Route{Service: signingName, Owns: h.claimsRequest}))
}

// claimsRequest reports whether r is a request this handler serves.
func (h *Handler) claimsRequest(r *http.Request) bool {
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

	awsjson.WriteCErr(w, errorTable(), cerrors.New(cerrors.NotFound, "unknown path: "+r.URL.Path))
}

// decode reads a JSON body into v. An empty body leaves v as it is: a request
// without members may be sent without one.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if b, err := wire.PeekBody(r, 1); err == nil && len(b) == 0 {
		return true
	}

	return wire.DecodeJSON(w, r, v)
}

// reply writes body, or err when it is set.
func reply(w http.ResponseWriter, body any, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, body)
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
