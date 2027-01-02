package cloudfunctions

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
)

// paramVersionID is the query parameter of a download URL made for a version.
const paramVersionID = "versionId"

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

	writeDownloadURL(w, r, p.fullName(), 0)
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
		err = h.checkRevision(r.Context(), name, strconv.FormatInt(int64(req.VersionID), 10))
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	writeDownloadURL(w, r, p.fullName(), int64(req.VersionID))
}

// checkRevision checks that version is the one the function is at.
func (h *Handler) checkRevision(ctx context.Context, name, version string) error {
	meta, err := h.gcp.Gen1Metadata(ctx, name)
	if err != nil {
		return err
	}

	return h.gcp.CheckFunctionRevision(name, version, strconv.FormatInt(meta.Version, 10))
}

// writeDownloadURL answers with the URL of the source of name. A URL made for a
// version serves that version only.
func writeDownloadURL(w http.ResponseWriter, r *http.Request, name string, version int64) {
	downloadURL := requestScheme(r) + "://" + r.Host + "/v1/" + name + ":" + actionDownloadSource
	if version != 0 {
		downloadURL += "?" + paramVersionID + "=" + strconv.FormatInt(version, 10)
	}

	writeJSON(w, http.StatusOK, downloadURLResponse{DownloadURL: downloadURL})
}

// downloadSource answers a GET of a generated download URL with the source
// archive of the function.
func (h *Handler) downloadSource(w http.ResponseWriter, r *http.Request, p v2Path) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	archive, err := h.versionedArchive(r.Context(), p, r.URL.Query().Get(paramVersionID))
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("Content-Type", contentTypeZip)
	_, _ = io.Copy(w, bytes.NewReader(archive))
}

// versionedArchive reads the source at version, or the current one for "". The
// function is held only for the read, not while the response is written.
func (h *Handler) versionedArchive(ctx context.Context, p v2Path, version string) ([]byte, error) {
	// No patch runs between the version check and the read.
	release := h.gcp.HoldGen1Function(ctx, p.fullName())
	defer release()

	if version != "" {
		if err := h.checkRevision(ctx, p.fullName(), version); err != nil {
			return nil, err
		}
	}

	return h.sourceArchive(ctx, p)
}

// sourceArchive returns the archive the backend keeps with the function: the
// source of its last deploy.
func (h *Handler) sourceArchive(ctx context.Context, p v2Path) ([]byte, error) {
	if _, err := h.functionForV2(ctx, p); err != nil {
		return nil, err
	}

	return h.gcp.FunctionSource(ctx, p.fullName())
}
