package cloudfunctions

import (
	"context"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// sourceStore is a backend that keeps the deployment package of each function.
type sourceStore interface {
	FunctionSource(name string) ([]byte, error)
	DropFunctionSource(name string)
}

// generateDownloadURLV2 serves the v2 functions:generateDownloadUrl. The URL
// points back at this server's downloadSource action, as the upload URL does at
// uploadSource.
func (h *Handler) generateDownloadURLV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	if _, err := h.functionForV2(r.Context(), p); err != nil {
		writeErr(w, err)
		return
	}

	writeDownloadURL(w, r, p.fullName())
}

// generateDownloadURL serves the v1 functions:generateDownloadUrl, which knows
// 1st gen functions only. Only the current version of a function is kept, so
// any other versionId is not found.
func (h *Handler) generateDownloadURL(w http.ResponseWriter, r *http.Request, p functionPath) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	var req generateDownloadURLRequest
	if !decodeOptionalJSON(w, r, &req, msgGenerateDownloadURL) {
		return
	}

	fn, err := h.functionForV2(r.Context(), v2Path{project: p.project, location: p.location, name: p.name})
	if err == nil {
		err = h.functionRules().CheckFunctionExists(p.name, fn.Environment == environmentGen1)
	}

	if err == nil && req.VersionID != 0 {
		err = h.functionRules().CheckFunctionRevision(
			p.name, fn.Environment, strconv.FormatInt(int64(req.VersionID), 10), orEmpty(fn.ServiceConfig).Revision)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	writeDownloadURL(w, r, p.fullName())
}

func writeDownloadURL(w http.ResponseWriter, r *http.Request, name string) {
	downloadURL := requestScheme(r) + "://" + r.Host + "/v1/" + name + ":" + actionDownloadSource

	writeJSON(w, http.StatusOK, downloadURLResponse{DownloadURL: downloadURL})
}

// downloadSource answers a GET of a generated download URL with the source
// archive of the function.
func (h *Handler) downloadSource(w http.ResponseWriter, r *http.Request, p v2Path) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	archive, err := h.sourceArchive(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("Content-Type", contentTypeZip)
	_, _ = w.Write(archive)
}

// sourceArchive returns the archive the backend keeps with the function: the
// source of its last deploy.
func (h *Handler) sourceArchive(ctx context.Context, p v2Path) ([]byte, error) {
	if _, err := h.functionForV2(ctx, p); err != nil {
		return nil, err
	}

	if backend, ok := h.fn.(sourceStore); ok {
		return backend.FunctionSource(p.fullName())
	}

	return nil, cerrors.Newf(cerrors.NotFound, "function %s has no source archive to download", p.name)
}

// dropSource removes the archive of a function whose new source has none.
func (h *Handler) dropSource(name string) {
	if backend, ok := h.fn.(sourceStore); ok {
		backend.DropFunctionSource(name)
	}
}
