package iam

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// fieldMaskHeader is the header form of the fields system parameter,
// X-Goog-FieldMask, in the canonical spelling of net/http.
// https://cloud.google.com/apis/docs/system-parameters
const fieldMaskHeader = "X-Goog-Fieldmask"

// requestedFields returns the response field selection of r in the grammar of
// gcprest.ParseFields, or "" when the full response is wanted. It writes a 400
// and returns false for a malformed selection.
func requestedFields(w http.ResponseWriter, r *http.Request) (string, bool) {
	q := r.URL.Query()

	raw := q.Get("fields")
	if raw == "" {
		raw = q.Get("$fields")
	}

	if raw == "" {
		raw = r.Header.Get(fieldMaskHeader)
	}

	if raw == "" {
		return "", true
	}

	// A FieldMask separates path segments with dots and may use the original
	// proto field names.
	expr := camelCase(strings.ReplaceAll(raw, ".", "/"))
	if _, err := gcprest.ParseFields(expr); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid field selection "+strconv.Quote(raw)+".")
		return "", false
	}

	return expr, true
}

// partialWriter holds back a response so that finish can reduce it to the
// selected fields.
type partialWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

// Unwrap lets gcprest.NoteError reach the wrapped writer.
func (p *partialWriter) Unwrap() http.ResponseWriter { return p.ResponseWriter }

func (p *partialWriter) WriteHeader(status int) { p.status = status }

func (p *partialWriter) Write(b []byte) (int, error) { return p.body.Write(b) }

// finish sends the held response, reduced to expr when the call succeeded.
// Errors are sent whole. The body is always JSON and says so, because it can
// repeat values of the request that a browser must not read as HTML.
func (p *partialWriter) finish(expr string) {
	w, body := p.ResponseWriter, p.body.Bytes()

	if p.status == http.StatusOK {
		filtered, err := gcprest.FilterFields(json.RawMessage(body), expr)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "could not filter the response: "+err.Error())
			return
		}

		body = filtered
	}

	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(p.status)
	_, _ = w.Write(body) //nolint:gosec // G705: the body is JSON and is sent with a JSON content type
}
