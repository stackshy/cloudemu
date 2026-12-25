package cloudrun

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// TestErrorsGolden pins what this package's error writers answer today:
// every cerrors code through each writer that takes an error, every reason,
// exception, sentinel or message keyword a writer tells apart, and every
// explicit (status, code) pair a handler passes to a writer. An F1 commit may
// change only the codes it names; an m-commit changes nothing.
func TestErrorsGolden(t *testing.T) {
	var cases []servetest.ErrorCase

	add := func(section, name string, write func(w http.ResponseWriter, r *http.Request)) {
		cases = append(cases, servetest.ErrorCase{Section: section, Name: name, Write: write})
	}
	codes := func(writer string, write func(w http.ResponseWriter, r *http.Request, err error)) {
		for _, code := range []cerrors.Code{
			cerrors.NotFound, cerrors.AlreadyExists, cerrors.InvalidArgument, cerrors.FailedPrecondition, cerrors.PermissionDenied,
			cerrors.Throttled, cerrors.Internal, cerrors.Unimplemented, cerrors.ResourceExhausted, cerrors.Unavailable,
			cerrors.Unauthenticated, cerrors.Aborted,
		} {
			add(servetest.ErrorSectionCodes, writer+" "+code.String(), func(w http.ResponseWriter, r *http.Request) {
				write(w, r, cerrors.New(code, servetest.ErrorGoldenMessage))
			})
		}
	}
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	reason("writeErr driver.ErrAborted", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrAborted) })
	pair("knMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { knMethodNotAllowed(w) })
	pair("writeError 400 FAILED_PRECONDITION", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "FAILED_PRECONDITION", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 INVALID_ARGUMENT", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "INVALID_ARGUMENT", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 NOT_FOUND", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "NOT_FOUND", servetest.ErrorGoldenMessage)
	})
	pair("writeError 405 METHOD_NOT_ALLOWED", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 405, "METHOD_NOT_ALLOWED", servetest.ErrorGoldenMessage)
	})
	pair("writeError 409 ABORTED", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 409, "ABORTED", servetest.ErrorGoldenMessage)
	})
	pair("writeError 409 ALREADY_EXISTS", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 409, "ALREADY_EXISTS", servetest.ErrorGoldenMessage)
	})
	pair("writeError 413 INVALID_ARGUMENT", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 413, "INVALID_ARGUMENT", servetest.ErrorGoldenMessage)
	})
	pair("writeError 500 INTERNAL", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 500, "INTERNAL", servetest.ErrorGoldenMessage)
	})
	pair("writeError 508 LOOP_DETECTED", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 508, "LOOP_DETECTED", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
