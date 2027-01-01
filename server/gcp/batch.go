package gcp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	// computeBatchPath is the Compute Engine HTTP batch endpoint.
	computeBatchPath = "/batch/compute/v1"

	// maxBatchBodyBytes caps the body of a whole batch request (10 MiB).
	maxBatchBodyBytes = 10 << 20

	// maxBatchCalls is Google's limit of calls in one batch request.
	maxBatchCalls = 1000

	batchContentType  = "application/http"
	headerContentID   = "Content-ID"
	headerContentType = "Content-Type"
	headerContentLen  = "Content-Length"
	headerEnd         = "\r\n\r\n"
	defaultVersion    = " HTTP/1.1"
)

var (
	errBatchEmpty = errors.New("0 items")
	errBatchSize  = fmt.Errorf("the batch request has more than %d calls", maxBatchCalls)
)

// batchHandler serves POST /batch/compute/v1: it runs every call of a
// multipart/mixed batch through the server and answers with one HTTP response
// per call, in the order of the calls.
type batchHandler struct {
	// server is the server the handler belongs to, set once it is built.
	server http.Handler
}

type batchCall struct {
	contentID string
	raw       []byte
}

// claims reports whether the request targets the Compute Engine batch endpoint.
func (*batchHandler) claims(r *http.Request) bool {
	return r.URL.Path == computeBatchPath
}

// Routes declares the batch endpoint.
func (h *batchHandler) Routes() []server.Route {
	return server.WithCodec(gcprest.LegacyAPI, sharedpath.Routes(sharedpath.Compute, h.claims, computeBatchPath))
}

func (h *batchHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	contentType := r.Header.Get(headerContentType)

	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/mixed" || params["boundary"] == "" {
		writeBadBatch(w, "Failed to parse batch request, error: the Content-Type must be multipart/mixed with a boundary, got '"+contentType+"'")

		return
	}

	// Every call is read before the first one runs, so a malformed batch
	// changes nothing.
	calls, err := readBatch(http.MaxBytesReader(w, r.Body, maxBatchBodyBytes), params["boundary"])
	if err != nil {
		writeBadBatch(w, "Failed to parse batch request, error: "+err.Error())
		return
	}

	var body bytes.Buffer

	mw := multipart.NewWriter(&body)

	for _, call := range calls {
		if err := writeBatchPart(mw, call.contentID, h.run(r, call.raw)); err != nil {
			gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, err.Error()))
			return
		}
	}

	if err := mw.Close(); err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, err.Error()))
		return
	}

	w.Header().Set(headerContentType, "multipart/mixed; boundary="+mw.Boundary())
	_, _ = w.Write(body.Bytes())
}

// writeBadBatch answers a request the batch endpoint cannot read.
func writeBadBatch(w http.ResponseWriter, msg string) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonBadRequest, msg))
}

// readBatch splits a batch body into its calls.
func readBatch(body io.Reader, boundary string) ([]batchCall, error) {
	mr := multipart.NewReader(body, boundary)

	var calls []batchCall

	for {
		part, err := mr.NextRawPart()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, err
		}

		if len(calls) == maxBatchCalls {
			return nil, errBatchSize
		}

		raw, err := io.ReadAll(part)
		if err != nil {
			return nil, err
		}

		calls = append(calls, batchCall{contentID: part.Header.Get(headerContentID), raw: raw})
	}

	if len(calls) == 0 {
		return nil, errBatchEmpty
	}

	return calls, nil
}

// run serves one call of the batch and returns its response.
func (h *batchHandler) run(outer *http.Request, raw []byte) *batchResponse {
	resp := &batchResponse{header: http.Header{}, status: http.StatusOK}

	call, err := parseBatchCall(raw)
	if err != nil {
		writeBadBatch(resp, "Failed to parse batch request, error: "+err.Error())
		return resp
	}

	addOuterQuery(call, outer)

	// The endpoint batches calls of its own API only, which rules out a batch
	// inside a batch too.
	target := NormalizeAlias(call)
	if !strings.HasPrefix(target.URL.Path, gcprest.BasePrefix) {
		writeBadBatch(resp,
			"The batch endpoint "+computeBatchPath+" does not serve "+call.Method+" "+call.URL.Path)

		return resp
	}

	// The headers of the batch request apply to each call, except the Content-
	// ones and those the call sets itself.
	for name, values := range outer.Header {
		if _, set := call.Header[name]; !set && !strings.HasPrefix(name, "Content-") {
			call.Header[name] = append([]string(nil), values...)
		}
	}

	if call.Host == "" {
		call.Host = outer.Host
	}

	call.TLS = outer.TLS
	call.RemoteAddr = outer.RemoteAddr

	// Google counts each call of a batch as a request of its own.
	h.server.ServeHTTP(resp, call.WithContext(intercept.NewRequest(outer.Context())))

	return resp
}

// addOuterQuery gives the call the query parameters of the batch request. As with
// headers, a parameter the call sets itself wins.
func addOuterQuery(call, outer *http.Request) {
	outerQuery := outer.URL.Query()
	if len(outerQuery) == 0 {
		return
	}

	query := call.URL.Query()

	for name, values := range outerQuery {
		if !query.Has(name) {
			query[name] = values
		}
	}

	call.URL.RawQuery = query.Encode()
}

// parseBatchCall parses the HTTP request held by one part of a batch. Clients
// may leave out the HTTP version of the request line, the blank line after the
// headers when there is no body, and the Content-Length when there is one.
func parseBatchCall(raw []byte) (*http.Request, error) {
	raw = bytes.TrimLeft(raw, "\r\n")

	if !bytes.Contains(raw, []byte(headerEnd)) && !bytes.Contains(raw, []byte("\n\n")) {
		raw = append(raw, headerEnd...)
	}

	br := bufio.NewReader(bytes.NewReader(withHTTPVersion(raw)))

	call, err := http.ReadRequest(br)
	if err != nil {
		return nil, err
	}

	if call.Header.Get(headerContentLen) != "" || len(call.TransferEncoding) > 0 {
		return call, nil
	}

	body, err := io.ReadAll(br)
	if err != nil {
		return nil, err
	}

	if body = bytes.TrimSpace(body); len(body) > 0 {
		call.Body = io.NopCloser(bytes.NewReader(body))
		call.ContentLength = int64(len(body))
	}

	return call, nil
}

// withHTTPVersion returns the call with HTTP/1.1 added to a request line that
// holds only a method and a path. Any other call is returned as it is.
func withHTTPVersion(raw []byte) []byte {
	const methodAndPath = 2

	line, rest, _ := bytes.Cut(raw, []byte("\n"))

	fields := bytes.Fields(line)
	if len(fields) != methodAndPath {
		return raw
	}

	return slices.Concat(bytes.Join(fields, []byte(" ")), []byte(defaultVersion+"\r\n"), rest)
}

// writeBatchPart writes one response as an application/http part.
func writeBatchPart(mw *multipart.Writer, callID string, resp *batchResponse) error {
	header := textproto.MIMEHeader{}
	header.Set(headerContentType, batchContentType)

	if id := responseContentID(callID); id != "" {
		header.Set(headerContentID, id)
	}

	part, err := mw.CreatePart(header)
	if err != nil {
		return err
	}

	resp.header.Set(headerContentLen, strconv.Itoa(resp.body.Len()))

	var head bytes.Buffer

	fmt.Fprintf(&head, "HTTP/1.1 %d %s\r\n", resp.status, http.StatusText(resp.status))

	err = resp.header.Write(&head)
	if err != nil {
		return err
	}

	head.WriteString("\r\n")

	if _, err = part.Write(head.Bytes()); err != nil {
		return err
	}

	_, err = part.Write(resp.body.Bytes())

	return err
}

// responseContentID is the Content-ID of the response to the call with id: the
// same id prefixed with "response-", inside the angle brackets if it has them.
func responseContentID(id string) string {
	if id == "" {
		return ""
	}

	if rest, ok := strings.CutPrefix(id, "<"); ok {
		return "<response-" + rest
	}

	return "response-" + id
}

// batchResponse collects the response to one call of a batch.
type batchResponse struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func (b *batchResponse) Header() http.Header { return b.header }

func (b *batchResponse) WriteHeader(status int) {
	if !b.wroteHeader {
		b.status, b.wroteHeader = status, true
	}
}

func (b *batchResponse) Write(p []byte) (int, error) {
	b.wroteHeader = true

	return b.body.Write(p)
}
