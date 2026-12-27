package server

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

// resultWriter passes a response through and keeps its status, size and times
// and the error its writer noted, for the audit stage. It forwards http.Flusher,
// http.Hijacker and io.ReaderFrom, and Unwrap lets http.ResponseController
// reach the writer below.
type resultWriter struct {
	http.ResponseWriter
	clock            config.Clock
	start, firstByte time.Time
	status           int
	code, message    string
	sent             int64
	body             *countedBody
}

func newResultWriter(w http.ResponseWriter, clock config.Clock) *resultWriter {
	return &resultWriter{ResponseWriter: w, clock: clock, start: clock.Now()}
}

// countedBody counts what is read of a request body.
type countedBody struct {
	io.ReadCloser
	n int64
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.n += int64(n)

	return n, err
}

// countBody returns r with a body that counts what is read of it.
func (w *resultWriter) countBody(r *http.Request) *http.Request {
	if r.Body == nil || r.Body == http.NoBody {
		return r
	}

	w.body = &countedBody{ReadCloser: r.Body}

	r = r.WithContext(r.Context())
	r.Body = w.body

	return r
}

// WriteHeader keeps the final status; a 1xx is not one.
func (w *resultWriter) WriteHeader(status int) {
	if w.status == 0 && status >= http.StatusOK {
		w.answer(status)
	}

	w.ResponseWriter.WriteHeader(status)
}

func (w *resultWriter) Write(p []byte) (int, error) {
	w.implicitOK()

	n, err := w.ResponseWriter.Write(p)
	w.sent += int64(n)

	return n, err
}

// ReadFrom keeps the ReadFrom of the writer below for io.Copy.
func (w *resultWriter) ReadFrom(r io.Reader) (int64, error) {
	w.implicitOK()

	n, err := io.Copy(w.ResponseWriter, r)
	w.sent += n

	return n, err
}

// answer keeps the final status and when the response started.
func (w *resultWriter) answer(status int) { w.status, w.firstByte = status, w.clock.Now() }

func (w *resultWriter) implicitOK() {
	if w.status == 0 {
		w.answer(http.StatusOK)
	}
}

// NoteError implements wire.ErrorNoter.
func (w *resultWriter) NoteError(code, message string) { w.code, w.message = code, message }

func (w *resultWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *resultWriter) Flush() { _ = w.FlushError() }

func (w *resultWriter) FlushError() error {
	w.implicitOK()

	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *resultWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if w.status == 0 {
		w.answer(http.StatusSwitchingProtocols)
	}

	return http.NewResponseController(w.ResponseWriter).Hijack()
}

// result is what the request answered at stage s. A handler that wrote
// nothing answered 200.
func (w *resultWriter) result(s Stage) Result {
	w.implicitOK()

	res := Result{
		Status: w.status, ErrorCode: w.code, ErrorMessage: w.message, Stage: s,
		BytesSent: w.sent, FirstByte: w.firstByte.Sub(w.start), Total: w.clock.Now().Sub(w.start),
	}

	if w.body != nil {
		res.BytesReceived = w.body.n
	}

	return res
}
