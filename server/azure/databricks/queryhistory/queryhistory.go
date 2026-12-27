// Package queryhistory implements the Databricks SQL query-history data-plane
// REST API (the /api/2.0/sql/history/queries surface) as a server.Handler.
//
// Tools read it with the real databricks-sdk-go WorkspaceClient
// (w.QueryHistory.List) to find idle warehouses.
//
// Covered endpoint:
//
//	GET /api/2.0/sql/history/queries
package queryhistory

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Path segment positions after splitting on "/": [api, ver, sql, history, queries].
const (
	idxAPI     = 0
	idxSQL     = 2
	idxHistory = 3
	idxQueries = 4
	minSegs    = 5
)

// Handler serves the Databricks SQL query-history endpoint.
type Handler struct {
	dp driver.QueryHistory
}

// New returns a query-history handler over dp.
func New(dp driver.QueryHistory) *Handler { return &Handler{dp: dp} }

// claims accepts exactly /api/{ver}/sql/history/queries. Requiring the exact
// segment count keeps any future sub-resource (e.g. .../queries/{id}) from
// being swallowed and served an empty list instead of a 501.
func (*Handler) claims(r *http.Request) bool {
	parts := splitPath(r.URL.Path)
	if len(parts) != minSegs || parts[idxAPI] != "api" {
		return false
	}

	return parts[idxSQL] == "sql" && parts[idxHistory] == "history" && parts[idxQueries] == "queries"
}

// Routes declares the query history API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/sql/history/queries"}, Owns: h.claims,
	}})
}

// listResponse mirrors sql.ListQueriesResponse.
type listResponse struct {
	Res         []queryInfo `json:"res"`
	HasNextPage bool        `json:"has_next_page"`
}

// queryInfo mirrors sql.QueryInfo.
type queryInfo struct {
	QueryID     string `json:"query_id"`
	WarehouseID string `json:"warehouse_id"`
	QueryText   string `json:"query_text"`
	Status      string `json:"status"`
}

// ServeHTTP returns the query history of the workspace in one page.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "INVALID_PARAMETER_VALUE", "method not allowed")

		return
	}

	queries, err := h.dp.ListSQLQueries(r.Context(), scope.DataPlaneID(r.Context()))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	res := make([]queryInfo, 0, len(queries))
	for _, q := range queries {
		res = append(res, queryInfo{QueryID: q.ID, WarehouseID: q.WarehouseID, QueryText: q.Text, Status: q.Status})
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(listResponse{Res: res})
}

func splitPath(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

// errorBody is the Databricks error envelope shape.
type errorBody struct {
	ErrorCode string `json:"error_code"`
	Message   string `json:"message"`
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{ErrorCode: code, Message: msg})
}
