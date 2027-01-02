package cloudfunctions

import (
	"context"
	"io"
	"net/http"
	"net/url"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// generateUploadURL answers functions:generateUploadUrl, the first step of a
// source-upload deploy.
func (h *Handler) generateUploadURL(w http.ResponseWriter, r *http.Request, p functionPath) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	uploadURL, _, ok := h.mintUploadURL(w, r, p.project, p.location)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"uploadUrl": uploadURL})
}

// mintUploadURL opens an upload slot and returns its URL and token. Real Cloud
// Functions returns a signed Cloud Storage URL; this one points back at this
// server's functions:uploadSource action. It writes the error response and
// returns false on failure.
func (h *Handler) mintUploadURL(w http.ResponseWriter, r *http.Request, project, location string) (uploadURL, token string, ok bool) {
	if h.uploads == nil {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "source uploads are not available from this backend")
		return "", "", false
	}

	token, err := h.uploads.GenerateUploadURL(r.Context())
	if err != nil {
		writeErr(w, err)
		return "", "", false
	}

	return sourcePutURL(r, project, location, token), token, true
}

// sourcePutURL is the URL the source of an upload slot is PUT to.
func sourcePutURL(r *http.Request, project, location, token string) string {
	return requestScheme(r) + "://" + r.Host + pathPrefix + project + "/" + locationsSeg + "/" + location +
		"/" + functionsSeg + ":" + actionUploadSource + "?token=" + token
}

// requestScheme returns the URL scheme the request arrived on.
func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}

	return "http"
}

// uploadSource accepts the PUT of a source zip to a generated upload URL. It
// mirrors the signed-URL PUT clients make to Cloud Storage: no Authorization,
// content-type application/zip.
func (h *Handler) uploadSource(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	if h.uploads == nil {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "source uploads are not available from this backend")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxUploadBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "read upload body: "+err.Error())
		return
	}

	if err := h.uploads.PutUpload(uploadContext(r), r.URL.Query().Get("token"), body); err != nil {
		writeErr(w, err)
		return
	}

	// Cloud Storage answers a signed-URL PUT with 200 and an empty body.
	w.WriteHeader(http.StatusOK)
}

// uploadContext carries the project of the upload URL, which is the only one its
// token is good under.
func uploadContext(r *http.Request) context.Context {
	p, ok := parseFunctionsPath(r.URL.Path)
	if !ok {
		return r.Context()
	}

	return scope.WithProject(r.Context(), p.project)
}

// consumeUpload moves the source uploaded to uploadURL into cfg.Code and marks
// the deployment as using the http framework. A URL this server did not mint,
// a slot already used and one nothing was uploaded to are all rejected, so a
// create never registers a function that does not run the intended code.
func (h *Handler) consumeUpload(ctx context.Context, uploadURL string, cfg *sdrv.FunctionConfig) error {
	if h.uploads == nil {
		return cerrors.New(cerrors.InvalidArgument, "unknown or already-consumed sourceUploadUrl")
	}

	code, err := h.uploads.TakeUpload(ctx, uploadToken(uploadURL))
	if err != nil {
		return err
	}

	cfg.Code = code
	cfg.Framework = frameworkHTTP

	return nil
}

// uploadToken extracts the ?token= value from a generated upload URL. It returns
// "" when the URL is not one this server minted.
func uploadToken(uploadURL string) string {
	u, err := url.Parse(uploadURL)
	if err != nil {
		return ""
	}

	return u.Query().Get("token")
}
