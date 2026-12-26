package server

import (
	"bufio"
	"io"
	"net"
	"net/http"
)

// resultWriter passes a response through and keeps its status and the error
// its writer noted, for the audit stage. It forwards http.Flusher,
// http.Hijacker and io.ReaderFrom, and Unwrap lets http.ResponseController
// reach the writer below.
type resultWriter struct {
	http.ResponseWriter
	status        int
	code, message string
}

// WriteHeader keeps the final status; a 1xx is not one.
func (w *resultWriter) WriteHeader(status int) {
	if w.status == 0 && status >= http.StatusOK {
		w.status = status
	}

	w.ResponseWriter.WriteHeader(status)
}

func (w *resultWriter) Write(p []byte) (int, error) {
	w.implicitOK()

	return w.ResponseWriter.Write(p)
}

// ReadFrom keeps the ReadFrom of the writer below for io.Copy.
func (w *resultWriter) ReadFrom(r io.Reader) (int64, error) {
	w.implicitOK()

	return io.Copy(w.ResponseWriter, r)
}

func (w *resultWriter) implicitOK() {
	if w.status == 0 {
		w.status = http.StatusOK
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
		w.status = http.StatusSwitchingProtocols
	}

	return http.NewResponseController(w.ResponseWriter).Hijack()
}

// result is what the request answered at stage s. A handler that wrote
// nothing answered 200.
func (w *resultWriter) result(s Stage) Result {
	w.implicitOK()

	return Result{Status: w.status, ErrorCode: w.code, ErrorMessage: w.message, Stage: s}
}
