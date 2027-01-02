package cloudfunctions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// paramVersionID is the query parameter of a download URL made for a version.
const paramVersionID = "versionId"

// paramSourceSHA256 names the archive a versioned download URL was made for. A
// direct Go update changes the source without a new version.
const paramSourceSHA256 = "sourceSha256"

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

	writeDownloadURL(w, r, p.fullName(), url.Values{})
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

	query := url.Values{}
	if err == nil && req.VersionID != 0 {
		query, err = h.versionQuery(r.Context(), name, strconv.FormatInt(int64(req.VersionID), 10))
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	writeDownloadURL(w, r, name, query)
}

// versionQuery is the query of a URL made for a version: the version and the
// digest of the archive the function has now.
func (h *Handler) versionQuery(ctx context.Context, name, version string) (url.Values, error) {
	if err := h.checkRevision(ctx, name, version); err != nil {
		return nil, err
	}

	archive, err := h.gcp.FunctionSource(ctx, name, version)
	// A function without an archive gets a URL that never serves a later one.
	if err != nil && !cerrors.IsNotFound(err) {
		return nil, err
	}

	return url.Values{paramVersionID: {version}, paramSourceSHA256: {digest(archive)}}, nil
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:])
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
// version serves that version only, with the archive it had then.
func writeDownloadURL(w http.ResponseWriter, r *http.Request, name string, query url.Values) {
	downloadURL := requestScheme(r) + "://" + r.Host + "/v1/" + name + ":" + actionDownloadSource
	if len(query) > 0 {
		downloadURL += "?" + query.Encode()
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

	query := r.URL.Query()

	archive, err := h.versionedArchive(r.Context(), p, query.Get(paramVersionID))
	if want := query.Get(paramSourceSHA256); err == nil && want != "" && want != digest(archive) {
		err = cerrors.Newf(cerrors.NotFound, "the source of function %s has changed since this URL was made", p.fullName())
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("Content-Type", contentTypeZip)
	_, _ = io.Copy(w, bytes.NewReader(archive))
}

// versionedArchive returns the archive the backend keeps with the function, the
// source of its last deploy, at version or the current one for "". The backend
// returns a copy, so nothing is held while the response is written.
func (h *Handler) versionedArchive(ctx context.Context, p v2Path, version string) ([]byte, error) {
	if _, err := h.functionForV2(ctx, p); err != nil {
		return nil, err
	}

	return h.gcp.FunctionSource(ctx, p.fullName(), version)
}
