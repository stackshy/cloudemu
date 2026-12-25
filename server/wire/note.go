package wire

import "net/http"

// ErrorNoter is implemented by a response writer that wants to know which
// error a handler answered with, without reading the response body. The
// audit stage uses it to record the error code and message of a failed call.
type ErrorNoter interface {
	NoteError(code, message string)
}

// NoteError passes the error code and message of an error response to the
// ErrorNoter under w, when there is one. Every low-level error writer calls
// it before it writes the body.
func NoteError(w http.ResponseWriter, code, message string) {
	for w != nil {
		if n, ok := w.(ErrorNoter); ok {
			n.NoteError(code, message)
			return
		}

		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}

		w = u.Unwrap()
	}
}
