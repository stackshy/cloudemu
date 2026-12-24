package azurearm

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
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

// PutTarget names the operation-status endpoint of a resource provider.
type PutTarget struct {
	Provider        string // e.g. "Microsoft.Network"
	DefaultLocation string // used when neither the resource nor its parent has a location
	OperationID     func() string
}

// ServePut serves a createOrUpdate PUT the way ARM answers it. Before the
// write it checks with a GET whether the resource exists; the reply is then
// 201 for a create and 200 for a replace, each with an Azure-AsyncOperation
// header naming the resource's region. Other replies (errors, 202) keep their
// status. Bodies leave only as JSON.
//
//nolint:gocritic // rp is a request-scoped value
func ServePut(w http.ResponseWriter, r *http.Request, rp ResourcePath, target PutTarget, serve http.HandlerFunc) {
	created := get(r, "", serve).status != http.StatusOK

	rec := newRecorder()
	serve(rec, r)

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

		setAsyncOperation(w.Header(), func() string {
			return OperationStatusURL(r, rp.Subscription, target.Provider, putLocation(r, rp, rec, target, serve), target.OperationID())
		})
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

// putLocation is the region of the resource a PUT wrote: its own location,
// else its parent's, else the provider default.
//
//nolint:gocritic // rp is a request-scoped value
func putLocation(r *http.Request, rp ResourcePath, rec *recorder, target PutTarget, serve http.HandlerFunc) string {
	loc := locationOf(rec.body.Bytes())
	if loc == "" && rp.SubResource != "" {
		parent := BuildResourceID(rp.Subscription, rp.ResourceGroup, rp.Provider, rp.ResourceType, rp.ResourceName)
		loc = locationOf(get(r, parent, serve).body.Bytes())
	}

	if loc == "" {
		loc = target.DefaultLocation
	}

	return loc
}

// setAsyncOperation adds Azure-AsyncOperation and Retry-After: 0 (the
// operation has already finished) unless the handler set them.
func setAsyncOperation(h http.Header, opURL func() string) {
	//nolint:staticcheck // handlers may set the header under ARM's spelling, a non-canonical key
	if len(h[asyncOperationHeader]) > 0 || h.Get(http.CanonicalHeaderKey(asyncOperationHeader)) != "" {
		return
	}

	h[asyncOperationHeader] = []string{opURL()}

	if h.Get(retryAfterHeader) == "" {
		h.Set(retryAfterHeader, "0")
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

// OperationStatusURL is the locations/{location}/operationStatuses URL of an
// operation under provider, on the host the request came in on.
func OperationStatusURL(r *http.Request, subscription, provider, location, opID string) string {
	return requestScheme(r) + "://" + r.Host + "/subscriptions/" + subscription + "/providers/" + provider +
		"/locations/" + location + "/operationStatuses/" + opID + "?api-version=2024-05-01"
}

// requestScheme is the scheme the request came in on.
func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}

	return "http"
}
