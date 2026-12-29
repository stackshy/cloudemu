package kusto

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Kusto query data-plane wire paths.
const (
	pathMgmt    = "/v1/rest/mgmt"
	pathQueryV1 = "/v1/rest/query"
	pathQueryV2 = "/v2/rest/query"

	dataMaxBodyBytes = 1 << 20
)

// DataPlaneHandler serves the query endpoint of every cluster.
type DataPlaneHandler struct {
	tables driver.Tables
}

// NewDataPlane returns a query endpoint handler over tables.
func NewDataPlane(tables driver.Tables) *DataPlaneHandler {
	return &DataPlaneHandler{tables: tables}
}

// claims accepts the Kusto data-plane wire paths. Query is allowed over GET and
// POST (as the SDK permits); mgmt is POST-only. Matching is case-insensitive and
// tolerant of a trailing slash.
func (*DataPlaneHandler) claims(r *http.Request) bool {
	switch dataPath(r.URL.Path) {
	case pathMgmt:
		return r.Method == http.MethodPost
	case pathQueryV1, pathQueryV2:
		return r.Method == http.MethodPost || r.Method == http.MethodGet
	default:
		return isAuthMetadataRequest(r)
	}
}

// Routes declares the management, query and sign-in settings endpoints.
func (h *DataPlaneHandler) Routes() []server.Route {
	routes := make([]server.Route, 0, len(dataPaths)+1)
	routes = append(routes, server.Route{Service: providerName, DataPlane: scope.DataPlaneKusto,
		Match: server.Match{Template: pathAuthMetadata, Methods: []string{http.MethodGet}}, Owns: h.claims, Public: server.Always})

	for _, p := range dataPaths {
		routes = append(routes, server.Route{Service: providerName, DataPlane: scope.DataPlaneKusto,
			Match: server.Match{Template: p}, Owns: h.claims})
	}

	return server.WithCodec(azurearm.DataPlane(mgmtErrors()), routes)
}

// dataPaths are the management and query endpoints, as clients write them.
//
//nolint:gochecknoglobals // read-only route table
var dataPaths = []string{pathMgmt, pathQueryV1, pathQueryV2}

// dataPath canonicalises a request path to one of the known data-plane paths, or
// "" when it is none of them.
func dataPath(p string) string {
	p = strings.ToLower(strings.TrimRight(p, "/"))
	switch p {
	case pathMgmt, pathQueryV1, pathQueryV2, pathAuthMetadata:
		return p
	default:
		return ""
	}
}

// dataRequest is the request body shared by the management and query endpoints. Properties
// (Options / Parameters) is accepted but ignored in this increment.
type dataRequest struct {
	DB         string          `json:"db"`
	CSL        string          `json:"csl"`
	Properties json.RawMessage `json:"properties,omitempty"`
}

// ServeHTTP decodes the request body and routes by canonical path.
func (h *DataPlaneHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isAuthMetadataRequest(r) {
		serveAuthMetadata(w, r)
		return
	}

	req, ok := decodeDataRequest(w, r)
	if !ok {
		return
	}

	switch dataPath(r.URL.Path) {
	case pathMgmt:
		h.serveMgmt(w, r, req)
	case pathQueryV1, pathQueryV2:
		h.serveQuery(w, r, req)
	default:
		writeDataError(w, http.StatusNotFound, "PathNotFound", "unknown Kusto data-plane path")
	}
}

func decodeDataRequest(w http.ResponseWriter, r *http.Request) (dataRequest, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, dataMaxBodyBytes)

	var req dataRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		writeDataError(w, http.StatusBadRequest, "BadRequest", "malformed request body: "+err.Error())
		return dataRequest{}, false
	}

	return req, true
}

// queryDatabase names the database db of the cluster the request belongs to.
func queryDatabase(r *http.Request, db string) driver.QueryDatabase {
	req, _ := scope.FromContext(r.Context())

	return driver.QueryDatabase{Cluster: req.DataPlane.ID, Name: db}
}
