package cloudfunctions

import (
	"context"
	"net/http"
	"strconv"

	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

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

	name := p.fullName()

	// The v1 method is that of a 1st gen function.
	err := h.gcp.CheckGen1Name(r.Context(), name)
	if err == nil {
		_, err = h.fn.GetFunction(r.Context(), name)
	}

	if err == nil && req.VersionID != 0 {
		var meta *sdrv.Gen1Metadata

		if meta, err = h.gcp.Gen1Metadata(r.Context(), name); err == nil {
			err = h.gcp.CheckFunctionRevision(name,
				strconv.FormatInt(int64(req.VersionID), 10), strconv.FormatInt(meta.Version, 10))
		}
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

	return h.gcp.FunctionSource(ctx, p.fullName())
}
