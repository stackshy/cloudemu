// Package sqlwarehouses implements the Databricks SQL Warehouses data-plane
// REST API (the /api/2.0/sql/warehouses surface) as a server.Handler. Point the
// real github.com/databricks/databricks-sdk-go WorkspaceClient at a server
// registered with a Handler from New and w.Warehouses works end-to-end.
//
// Covered endpoints:
//
//	POST   /api/2.0/sql/warehouses
//	GET    /api/2.0/sql/warehouses
//	GET    /api/2.0/sql/warehouses/{id}
//	POST   /api/2.0/sql/warehouses/{id}/edit
//	DELETE /api/2.0/sql/warehouses/{id}
//	POST   /api/2.0/sql/warehouses/{id}/start
//	POST   /api/2.0/sql/warehouses/{id}/stop
package sqlwarehouses

import (
	"encoding/json"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const maxBodyBytes = 5 << 20

// connectPort is the port ODBC and JDBC clients connect to.
const connectPort = 443

// Path segment positions after splitting on "/".
const (
	idxAPI       = 0
	idxSQL       = 2
	idxWarehouse = 3
	idxID        = 4
	idxAction    = 5
)

// minMatchSegs is the [api, ver, sql, warehouses] segment count routing needs.
const minMatchSegs = 4

// endpointTagPair / endpointTags mirror sql.EndpointTagPair / sql.EndpointTags,
// the wire shape of a warehouse's "tags" object.
type endpointTagPair struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type endpointTags struct {
	CustomTags []endpointTagPair `json:"custom_tags"`
}

func (t *endpointTags) toMap() map[string]string {
	if t == nil || len(t.CustomTags) == 0 {
		return nil
	}

	out := make(map[string]string, len(t.CustomTags))
	for _, p := range t.CustomTags {
		out[p.Key] = p.Value
	}

	return out
}

// tagsToWire renders a tag map back into the {custom_tags: [{key,value}]} wire
// shape, with keys sorted so the output is deterministic.
func tagsToWire(tags map[string]string) *endpointTags {
	if len(tags) == 0 {
		return nil
	}

	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	pairs := make([]endpointTagPair, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, endpointTagPair{Key: k, Value: tags[k]})
	}

	return &endpointTags{CustomTags: pairs}
}

// Handler serves the Databricks SQL Warehouses data-plane REST API.
type Handler struct {
	dp driver.SQLWarehouses
}

// New returns a SQL Warehouses handler backed by dp.
func New(dp driver.SQLWarehouses) *Handler { return &Handler{dp: dp} }

// claims accepts /api/{ver}/sql/warehouses/... paths.
func (*Handler) claims(r *http.Request) bool {
	parts := splitPath(r.URL.Path)
	if len(parts) < minMatchSegs || parts[idxAPI] != "api" {
		return false
	}

	return parts[idxSQL] == "sql" && parts[idxWarehouse] == "warehouses"
}

// Routes declares the SQL warehouses API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/sql/warehouses/**"}, Owns: h.claims,
	}})
}

// ServeHTTP routes by path shape: collection (create/list) vs. item (get/edit/
// delete/start/stop).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := splitPath(r.URL.Path)
	if len(parts) < minMatchSegs {
		writeErr(w, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST", "unsupported path")

		return
	}

	if len(parts) == minMatchSegs {
		h.serveCollection(w, r)

		return
	}

	h.serveItem(w, r, parts)
}

// serveCollection handles /api/2.0/sql/warehouses (POST create, GET list).
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.create(w, r)
	case http.MethodGet:
		h.list(w, r)
	default:
		methodNotAllowed(w)
	}
}

// serveItem handles /api/2.0/sql/warehouses/{id}[/{action}].
func (h *Handler) serveItem(w http.ResponseWriter, r *http.Request, parts []string) {
	id := parts[idxID]

	if len(parts) > idxAction {
		h.serveItemAction(w, r, id, parts[idxAction])

		return
	}

	switch r.Method {
	case http.MethodGet:
		h.get(w, r, id)
	case http.MethodDelete:
		answer(w, h.dp.DeleteSQLWarehouse(r.Context(), scope.DataPlaneID(r.Context()), id))
	default:
		methodNotAllowed(w)
	}
}

// serveItemAction handles the /{id}/{edit,start,stop} sub-routes.
func (h *Handler) serveItemAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)

		return
	}

	switch action {
	case "edit":
		h.edit(w, r, id)
	case "start":
		answer(w, h.dp.StartSQLWarehouse(r.Context(), scope.DataPlaneID(r.Context()), id))
	case "stop":
		answer(w, h.dp.StopSQLWarehouse(r.Context(), scope.DataPlaneID(r.Context()), id))
	default:
		writeErr(w, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST", "unknown action: "+action)
	}
}

// editRequest is the subset of EditWarehouseRequest fields we honor.
type editRequest struct {
	Name           string        `json:"name"`
	ClusterSize    string        `json:"cluster_size"`
	AutoStopMins   *int          `json:"auto_stop_mins"`
	MaxNumClusters int           `json:"max_num_clusters"`
	MinNumClusters int           `json:"min_num_clusters"`
	Tags           *endpointTags `json:"tags"`
}

func (e *editRequest) toDriver() driver.SQLWarehouseEdit {
	return driver.SQLWarehouseEdit{
		Name: e.Name, ClusterSize: e.ClusterSize, AutoStopMins: e.AutoStopMins,
		MaxNumClusters: e.MaxNumClusters, MinNumClusters: e.MinNumClusters, Tags: e.Tags.toMap(),
	}
}

// createRequest is the subset of CreateWarehouseRequest fields we honor.
type createRequest struct {
	editRequest

	EnablePhoton            bool   `json:"enable_photon"`
	EnableServerlessCompute bool   `json:"enable_serverless_compute"`
	CreatorName             string `json:"creator_name"`
	WarehouseType           string `json:"warehouse_type"`
	SpotInstancePolicy      string `json:"spot_instance_policy"`
}

type createResponse struct {
	ID string `json:"id"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if !decode(w, r, &req) {
		return
	}

	wh, err := h.dp.CreateSQLWarehouse(r.Context(), scope.DataPlaneID(r.Context()), &driver.SQLWarehouseConfig{
		SQLWarehouseEdit:        req.toDriver(),
		EnablePhoton:            req.EnablePhoton,
		EnableServerlessCompute: req.EnableServerlessCompute,
		CreatorName:             req.CreatorName,
		WarehouseType:           req.WarehouseType,
		SpotInstancePolicy:      req.SpotInstancePolicy,
	})
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, createResponse{ID: wh.ID})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, id string) {
	wh, err := h.dp.GetSQLWarehouse(r.Context(), scope.DataPlaneID(r.Context()), id)
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, toResponse(wh))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	warehouses, err := h.dp.ListSQLWarehouses(r.Context(), scope.DataPlaneID(r.Context()))
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	out := make([]map[string]any, 0, len(warehouses))
	for i := range warehouses {
		out = append(out, toResponse(&warehouses[i]))
	}

	writeJSON(w, map[string]any{"warehouses": out})
}

func (h *Handler) edit(w http.ResponseWriter, r *http.Request, id string) {
	var req editRequest
	if !decode(w, r, &req) {
		return
	}

	answer(w, h.dp.EditSQLWarehouse(r.Context(), scope.DataPlaneID(r.Context()), id, req.toDriver()))
}

// answer writes an empty object, or err.
func answer(w http.ResponseWriter, err error) {
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	writeJSON(w, struct{}{})
}

// toResponse renders a warehouse as the GetWarehouseResponse / EndpointInfo JSON
// shape shared by Get and List.
func toResponse(wh *driver.SQLWarehouse) map[string]any {
	path := "/sql/1.0/warehouses/" + wh.ID

	out := map[string]any{
		"id":                        wh.ID,
		"name":                      wh.Name,
		"cluster_size":              wh.ClusterSize,
		"state":                     wh.State,
		"auto_stop_mins":            wh.AutoStopMins,
		"max_num_clusters":          wh.MaxNumClusters,
		"min_num_clusters":          wh.MinNumClusters,
		"num_clusters":              wh.NumClusters,
		"enable_photon":             wh.EnablePhoton,
		"enable_serverless_compute": wh.EnableServerlessCompute,
		"creator_name":              wh.CreatorName,
		"warehouse_type":            wh.WarehouseType,
		"spot_instance_policy":      wh.SpotInstancePolicy,
		"odbc_params":               map[string]any{"hostname": wh.Host, "path": path, "port": connectPort, "protocol": "https"},
	}

	if wh.Host != "" {
		out["jdbc_url"] = "jdbc:spark://" + net.JoinHostPort(wh.Host, strconv.Itoa(connectPort)) +
			"/default;transportMode=http;ssl=1;AuthMech=3;httpPath=" + path + ";"
	}

	if tags := tagsToWire(wh.Tags); tags != nil {
		out["tags"] = tags
	}

	return out
}

// splitPath strips the leading/trailing "/" and returns the path segments.
func splitPath(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_PARAMETER_VALUE", "invalid JSON: "+err.Error())

		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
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

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, http.StatusMethodNotAllowed, "INVALID_PARAMETER_VALUE", "method not allowed")
}
