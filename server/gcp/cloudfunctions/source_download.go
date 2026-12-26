package cloudfunctions

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// sourceStore is a backend that keeps the deployment package of each function.
type sourceStore interface {
	FunctionSource(name string) ([]byte, error)
	DropFunctionSource(name string)
}

// uploadBucket is the bucket the v2 generateUploadUrl reports as the location
// of an uploaded source. It is not a bucket of the GCS backend: the upload is
// kept with the function.
func uploadBucket(p v2Path) string {
	return "gcf-v2-uploads-" + p.project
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

	downloadURL := requestScheme(r) + "://" + r.Host + "/v1/" + p.fullName() + ":" + actionDownloadSource

	writeJSON(w, http.StatusOK, gen2DownloadURLResponse{DownloadURL: downloadURL})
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
		return backend.FunctionSource(p.name)
	}

	return nil, cerrors.Newf(cerrors.NotFound, "function %s has no source archive to download", p.name)
}

// dropSource removes the archive of a function whose new source has none.
func (h *Handler) dropSource(name string) {
	if backend, ok := h.fn.(sourceStore); ok {
		backend.DropFunctionSource(name)
	}
}
