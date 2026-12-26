package azurearm

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Headers of an ARM long-running operation reply. Azure-AsyncOperation is kept
// in ARM's spelling.
const (
	asyncOperationHeader = "Azure-AsyncOperation"
	retryAfterHeader     = "Retry-After"
	contentTypeHeader    = "Content-Type"
	contentLengthHeader  = "Content-Length"
)

// recorder is a ResponseWriter that keeps the reply in memory.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newRecorder() *recorder { return &recorder{header: http.Header{}} }

func (rec *recorder) Header() http.Header { return rec.header }

func (rec *recorder) Write(b []byte) (int, error) {
	if rec.status == 0 {
		rec.status = http.StatusOK
	}

	return rec.body.Write(b)
}

func (rec *recorder) WriteHeader(status int) {
	if rec.status == 0 {
		rec.status = status
	}
}

// get serves a GET of path through serve and records the reply.
func get(r *http.Request, path string, serve http.HandlerFunc) *recorder {
	req := r.Clone(r.Context())
	req.Method = http.MethodGet
	req.Body = http.NoBody
	req.ContentLength = 0

	if path != "" {
		u := *r.URL
		u.Path = path
		u.RawPath = ""
		req.URL = &u
	}

	rec := newRecorder()
	serve(rec, req)

	return rec
}

// ServePut serves a createOrUpdate PUT the way ARM answers it. Before the
// write it checks with a GET whether the resource exists; the reply is then
// 201 for a create and 200 for a replace, each with the poll URL of the
// operation the write started. The write runs with the location of the body as
// its region, so the poll URL names it. Other replies (errors, 202) keep their
// status. Bodies leave only as JSON.
func ServePut(w http.ResponseWriter, r *http.Request, serve http.HandlerFunc) {
	created := get(r, "", serve).status != http.StatusOK

	rec := newRecorder()
	serve(rec, withBodyRegion(r))

	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}

	copyHeaders(w.Header(), rec.header)

	if status == http.StatusOK || status == http.StatusCreated {
		status = http.StatusOK
		if created {
			status = http.StatusCreated
		}

		AcceptAsync(w, r)
	}

	writeRecorded(w, status, rec.body.Bytes())
}

// copyHeaders copies the recorded headers except the body framing, which the
// JSON writer sets again.
func copyHeaders(dst, src http.Header) {
	for k, v := range src {
		if k != contentTypeHeader && k != contentLengthHeader {
			dst[k] = v
		}
	}
}

// writeRecorded sends a recorded reply. A JSON body goes out through the JSON
// encoder; anything else is dropped, since every ARM reply body is JSON.
func writeRecorded(w http.ResponseWriter, status int, body []byte) {
	if len(bytes.TrimSpace(body)) == 0 || !json.Valid(body) {
		w.WriteHeader(status)
		return
	}

	WriteJSON(w, status, json.RawMessage(body))
}

// withBodyRegion returns r with the location of its JSON body stamped as the
// region. The body stays readable.
func withBodyRegion(r *http.Request) *http.Request {
	// A body over the limit, or one that fails to read, is left to serve.
	head, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}

	if err != nil {
		return r
	}

	return r.WithContext(scope.WithRegion(r.Context(), locationOf(head)))
}

// locationOf reads the top-level location of a JSON resource body.
func locationOf(body []byte) string {
	var res struct {
		Location string `json:"location"`
	}

	if json.Unmarshal(body, &res) != nil {
		return ""
	}

	return strings.ReplaceAll(strings.ToLower(res.Location), " ", "")
}

// requestScheme is the scheme the request came in on.
func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}

	return "http"
}
