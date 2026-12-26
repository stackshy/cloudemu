// Package dbfs implements the Databricks DBFS data-plane REST API
// (the /api/2.0/dbfs/... surface) as a server.Handler. Point the real
// github.com/databricks/databricks-sdk-go WorkspaceClient at a server registered with this handler and w.Dbfs.Put,
// Read, List, Mkdirs, Delete, GetStatus, and the block-upload helpers
// (WriteFile via create/add-block/close) work end-to-end.
//
// Covered endpoints:
//
//	POST /api/2.0/dbfs/mkdirs        {path}
//	POST /api/2.0/dbfs/put           {path, contents(base64), overwrite}
//	POST /api/2.0/dbfs/create        {path, overwrite} -> {handle}
//	POST /api/2.0/dbfs/add-block     {handle, data(base64)}
//	POST /api/2.0/dbfs/close         {handle}
//	POST /api/2.0/dbfs/delete        {path, recursive}
//	GET  /api/2.0/dbfs/get-status    ?path=        -> {path, is_dir, file_size}
//	GET  /api/2.0/dbfs/list          ?path=        -> {files:[...]}
//	GET  /api/2.0/dbfs/read          ?path=&offset=&length= -> {bytes_read, data}
package dbfs

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const maxBodyBytes = 5 << 20

// Resource segment that this handler claims (3rd path segment after split).
const resDbfs = "dbfs"

// minSegs is the [api, ver, dbfs, action] segment count required to route.
const minSegs = 4

// Action path segments.
const (
	actMkdirs    = "mkdirs"
	actPut       = "put"
	actCreate    = "create"
	actAddBlock  = "add-block"
	actClose     = "close"
	actDelete    = "delete"
	actGetStatus = "get-status"
	actList      = "list"
	actRead      = "read"
)

// Databricks error codes.
const (
	codeInvalidParam = "INVALID_PARAMETER_VALUE"
	codeNotFoundPath = "ENDPOINT_NOT_FOUND"
	codeMalformed    = "MALFORMED_REQUEST"
	codeMethod       = "INVALID_PARAMETER_VALUE"
)

// Handler serves the DBFS data-plane REST API.
type Handler struct {
	dp driver.DBFS
}

// New returns a DBFS handler backed by dp.
func New(dp driver.DBFS) *Handler { return &Handler{dp: dp} }

// claims accepts /api/{ver}/dbfs/... paths.
func (*Handler) claims(r *http.Request) bool {
	parts := splitPath(r.URL.Path)

	return len(parts) >= minSegs && parts[0] == "api" && parts[2] == resDbfs
}

// Routes declares the DBFS API.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.JSONDataPlane(azurearm.DatabricksErrors()), []server.Route{{
		Service: "Microsoft.Databricks", DataPlane: scope.DataPlaneDatabricks,
		Match: server.Match{Template: "/api/{version}/" + resDbfs + "/**"}, Owns: h.claims,
	}})
}

// route binds an action to its required HTTP method and handler.
type route struct {
	method string
	fn     func(*Handler, http.ResponseWriter, *http.Request)
}

// routes maps each action segment to its handler. It is a method (not a global)
// to satisfy gochecknoglobals; the map is small and rebuilt per request.
func routes() map[string]route {
	return map[string]route{
		actMkdirs:    {http.MethodPost, (*Handler).mkdirs},
		actPut:       {http.MethodPost, (*Handler).put},
		actCreate:    {http.MethodPost, (*Handler).create},
		actAddBlock:  {http.MethodPost, (*Handler).addBlock},
		actClose:     {http.MethodPost, (*Handler).closeStream},
		actDelete:    {http.MethodPost, (*Handler).delete},
		actGetStatus: {http.MethodGet, (*Handler).getStatus},
		actList:      {http.MethodGet, (*Handler).list},
		actRead:      {http.MethodGet, (*Handler).read},
	}
}

// ServeHTTP routes by the action segment.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := splitPath(r.URL.Path)
	if len(parts) < minSegs {
		writeErr(w, http.StatusNotFound, codeNotFoundPath, "unsupported path")

		return
	}

	rt, ok := routes()[parts[3]]
	if !ok {
		writeErr(w, http.StatusNotFound, codeNotFoundPath, "unknown action: "+parts[3])

		return
	}

	if r.Method != rt.method {
		methodNotAllowed(w)

		return
	}

	rt.fn(h, w, r)
}

// answer writes an empty object, or err.
func answer(w http.ResponseWriter, err error) {
	if err != nil {
		databricks.WriteFileError(w, err)

		return
	}

	writeJSON(w, struct{}{})
}

type mkdirsRequest struct {
	Path string `json:"path"`
}

func (h *Handler) mkdirs(w http.ResponseWriter, r *http.Request) {
	var req mkdirsRequest
	if !decode(w, r, &req) {
		return
	}

	answer(w, h.dp.MakeDBFSDirs(r.Context(), scope.DataPlaneID(r.Context()), cleanPath(req.Path)))
}

type putRequest struct {
	Path      string `json:"path"`
	Contents  string `json:"contents"`
	Overwrite bool   `json:"overwrite"`
}

func (h *Handler) put(w http.ResponseWriter, r *http.Request) {
	var req putRequest
	if !decode(w, r, &req) {
		return
	}

	data, err := base64.StdEncoding.DecodeString(req.Contents)
	if err != nil {
		writeErr(w, http.StatusBadRequest, codeInvalidParam, "contents is not valid base64")

		return
	}

	answer(w, h.dp.PutDBFSFile(r.Context(), scope.DataPlaneID(r.Context()), cleanPath(req.Path), data, req.Overwrite))
}

type createRequest struct {
	Path      string `json:"path"`
	Overwrite bool   `json:"overwrite"`
}

type createResponse struct {
	Handle int64 `json:"handle"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if !decode(w, r, &req) {
		return
	}

	handle, err := h.dp.OpenDBFSStream(r.Context(), scope.DataPlaneID(r.Context()), cleanPath(req.Path), req.Overwrite)
	if err != nil {
		databricks.WriteFileError(w, err)

		return
	}

	writeJSON(w, createResponse{Handle: handle})
}

type addBlockRequest struct {
	Handle int64  `json:"handle"`
	Data   string `json:"data"`
}

func (h *Handler) addBlock(w http.ResponseWriter, r *http.Request) {
	var req addBlockRequest
	if !decode(w, r, &req) {
		return
	}

	data, err := base64.StdEncoding.DecodeString(req.Data)
	if err != nil {
		writeErr(w, http.StatusBadRequest, codeInvalidParam, "data is not valid base64")

		return
	}

	answer(w, h.dp.AppendDBFSStream(r.Context(), scope.DataPlaneID(r.Context()), req.Handle, data))
}

type closeRequest struct {
	Handle int64 `json:"handle"`
}

func (h *Handler) closeStream(w http.ResponseWriter, r *http.Request) {
	var req closeRequest
	if !decode(w, r, &req) {
		return
	}

	answer(w, h.dp.CloseDBFSStream(r.Context(), scope.DataPlaneID(r.Context()), req.Handle))
}

type deleteRequest struct {
	Path      string `json:"path"`
	Recursive bool   `json:"recursive"`
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	var req deleteRequest
	if !decode(w, r, &req) {
		return
	}

	answer(w, h.dp.DeleteDBFS(r.Context(), scope.DataPlaneID(r.Context()), cleanPath(req.Path), req.Recursive))
}

type fileInfo struct {
	Path     string `json:"path"`
	IsDir    bool   `json:"is_dir"`
	FileSize int64  `json:"file_size"`
}

func (h *Handler) getStatus(w http.ResponseWriter, r *http.Request) {
	e, err := h.dp.GetDBFSStatus(r.Context(), scope.DataPlaneID(r.Context()), cleanPath(r.URL.Query().Get("path")))
	if err != nil {
		databricks.WriteFileError(w, err)

		return
	}

	writeJSON(w, fileInfo{Path: e.Path, IsDir: e.IsDir, FileSize: e.Size})
}

type listResponse struct {
	Files []fileInfo `json:"files"`
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	entries, err := h.dp.ListDBFS(r.Context(), scope.DataPlaneID(r.Context()), cleanPath(r.URL.Query().Get("path")))
	if err != nil {
		databricks.WriteFileError(w, err)

		return
	}

	out := make([]fileInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, fileInfo{Path: e.Path, IsDir: e.IsDir, FileSize: e.Size})
	}

	writeJSON(w, listResponse{Files: out})
}

type readResponse struct {
	BytesRead int64  `json:"bytes_read"`
	Data      string `json:"data"`
}

func (h *Handler) read(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	offset, length, ok := parseReadRange(w, q.Get("offset"), q.Get("length"))
	if !ok {
		return
	}

	data, err := h.dp.ReadDBFSFile(r.Context(), scope.DataPlaneID(r.Context()), cleanPath(q.Get("path")), offset, length)
	if err != nil {
		databricks.WriteFileError(w, err)

		return
	}

	writeJSON(w, readResponse{BytesRead: int64(len(data)), Data: base64.StdEncoding.EncodeToString(data)})
}

// parseReadRange parses the offset/length query params (both optional).
func parseReadRange(w http.ResponseWriter, offsetStr, lengthStr string) (offset, length int64, ok bool) {
	var err error

	if offsetStr != "" {
		offset, err = strconv.ParseInt(offsetStr, 10, 64)
		if err != nil || offset < 0 {
			writeErr(w, http.StatusBadRequest, codeInvalidParam, "invalid offset")

			return 0, 0, false
		}
	}

	if lengthStr != "" {
		length, err = strconv.ParseInt(lengthStr, 10, 64)
		if err != nil || length < 0 {
			writeErr(w, http.StatusBadRequest, codeInvalidParam, "invalid length")

			return 0, 0, false
		}
	}

	return offset, length, true
}

// cleanPath normalizes a DBFS path to an absolute, slash-cleaned form. An empty
// or root-only input returns "/" for callers that accept it; truly empty input
// (after trimming) returns "".
func cleanPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}

	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}

	cleaned := path.Clean(p)

	return cleaned
}

// splitPath strips leading/trailing slashes and splits on "/".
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
		writeErr(w, http.StatusBadRequest, codeMalformed, "invalid JSON: "+err.Error())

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
	writeErr(w, http.StatusMethodNotAllowed, codeMethod, "method not allowed")
}
