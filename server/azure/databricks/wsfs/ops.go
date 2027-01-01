package wsfs

import (
	"encoding/base64"
	"io"
	"mime"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// importRequest is the POST /import body.
type importRequest struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Format    string `json:"format"`
	Language  string `json:"language"`
	Overwrite bool   `json:"overwrite"`
}

// exportResponse is the GET /export body.
type exportResponse struct {
	Content  string `json:"content"`
	FileType string `json:"file_type"`
}

// objectInfo is the wire shape returned by list and get-status.
type objectInfo struct {
	Path       string `json:"path"`
	ObjectType string `json:"object_type"`
	ObjectID   int64  `json:"object_id"`
	Language   string `json:"language,omitempty"`
}

// listResponse is the GET /list body.
type listResponse struct {
	Objects []objectInfo `json:"objects"`
}

// mkdirsRequest is the POST /mkdirs body.
type mkdirsRequest struct {
	Path string `json:"path"`
}

// deleteRequest is the POST /delete body.
type deleteRequest struct {
	Path      string `json:"path"`
	Recursive bool   `json:"recursive"`
}

func (h *Handler) serveImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		wsfsMethodNotAllowed(w)

		return
	}

	in, ok := decodeImport(w, r)
	if !ok {
		return
	}

	answer(w, h.dp.ImportWorkspaceObject(r.Context(), scope.DataPlaneID(r.Context()), in))
}

// decodeImport reads an import request: JSON with the content in base64, or a
// multipart form with the content as a file, as the SDK's Upload sends it.
func decodeImport(w http.ResponseWriter, r *http.Request) (in *driver.WorkspaceImport, ok bool) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mt == "multipart/form-data" {
		return decodeImportForm(w, r)
	}

	var req importRequest
	if !wsfsDecode(w, r, &req) {
		return nil, false
	}

	content, err := base64.StdEncoding.DecodeString(req.Content)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "content is not valid base64"))

		return nil, false
	}

	return &driver.WorkspaceImport{
		Path: normalizePath(req.Path), Format: req.Format, Language: req.Language, Content: content, Overwrite: req.Overwrite,
	}, true
}

func decodeImportForm(w http.ResponseWriter, r *http.Request) (in *driver.WorkspaceImport, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, wsfsMaxBodyBytes)

	file, _, err := r.FormFile("content")
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonDatabricksMalformedRequest, "invalid form: "+err.Error()))

		return nil, false
	}
	defer file.Close()

	content, err := io.ReadAll(file)
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonDatabricksMalformedRequest, "invalid form: "+err.Error()))

		return nil, false
	}

	return &driver.WorkspaceImport{
		Path: normalizePath(r.FormValue("path")), Format: r.FormValue("format"), Language: r.FormValue("language"),
		Content: content, Overwrite: r.FormValue("overwrite") == "true",
	}, true
}

func (h *Handler) serveExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		wsfsMethodNotAllowed(w)

		return
	}

	q := r.URL.Query()

	format := q.Get("format")
	if formats, ok := h.dp.(driver.WorkspaceExportFormats); ok {
		format = formats.ExportFormat(format)
	}

	content, err := h.dp.ExportWorkspaceObject(r.Context(), scope.DataPlaneID(r.Context()), normalizePath(q.Get("path")))
	if err != nil {
		databricks.WriteFileError(w, err)

		return
	}

	wsfsJSON(w, exportResponse{
		Content:  base64.StdEncoding.EncodeToString(content),
		FileType: format,
	})
}

func (h *Handler) serveList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		wsfsMethodNotAllowed(w)

		return
	}

	objects, err := h.dp.ListWorkspaceObjects(r.Context(), scope.DataPlaneID(r.Context()), normalizePath(r.URL.Query().Get("path")))
	if err != nil {
		databricks.WriteFileError(w, err)

		return
	}

	out := make([]objectInfo, 0, len(objects))
	for i := range objects {
		out = append(out, toObjectInfo(&objects[i]))
	}

	wsfsJSON(w, listResponse{Objects: out})
}

func (h *Handler) serveMkdirs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		wsfsMethodNotAllowed(w)

		return
	}

	var req mkdirsRequest
	if !wsfsDecode(w, r, &req) {
		return
	}

	answer(w, h.dp.MakeWorkspaceDirs(r.Context(), scope.DataPlaneID(r.Context()), normalizePath(req.Path)))
}

func (h *Handler) serveDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		wsfsMethodNotAllowed(w)

		return
	}

	var req deleteRequest
	if !wsfsDecode(w, r, &req) {
		return
	}

	answer(w, h.dp.DeleteWorkspaceObject(r.Context(), scope.DataPlaneID(r.Context()), normalizePath(req.Path), req.Recursive))
}

func (h *Handler) serveGetStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		wsfsMethodNotAllowed(w)

		return
	}

	obj, err := h.dp.GetWorkspaceObject(r.Context(), scope.DataPlaneID(r.Context()), normalizePath(r.URL.Query().Get("path")))
	if err != nil {
		databricks.WriteFileError(w, err)

		return
	}

	wsfsJSON(w, toObjectInfo(obj))
}

// answer writes an empty object, or err.
func answer(w http.ResponseWriter, err error) {
	if err != nil {
		databricks.WriteFileError(w, err)

		return
	}

	wsfsJSON(w, struct{}{})
}

func toObjectInfo(o *driver.WorkspaceObject) objectInfo {
	return objectInfo{Path: o.Path, ObjectType: o.Type, ObjectID: o.ID, Language: o.Language}
}
