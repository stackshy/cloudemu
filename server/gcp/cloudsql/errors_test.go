package cloudsql

import (
	flagpkg "flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

var updateErrorsGolden = flagpkg.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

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
	codes("writeInstanceErr", func(w http.ResponseWriter, r *http.Request, err error) { writeInstanceErr(w, err) })
	reason("writeErr driver.ErrSettingsVersionMismatch", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrSettingsVersionMismatch) })
	reason("writeInstanceErr driver.ErrSettingsVersionMismatch", func(w http.ResponseWriter, r *http.Request) { writeInstanceErr(w, driver.ErrSettingsVersionMismatch) })
	pair("writeError 400 FAILED_PRECONDITION", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "FAILED_PRECONDITION", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 INVALID_ARGUMENT", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "INVALID_ARGUMENT", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 OPERATION_NOT_SUPPORTED", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "OPERATION_NOT_SUPPORTED", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 NOT_FOUND", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "NOT_FOUND", servetest.ErrorGoldenMessage)
	})
	pair("writeError 405 METHOD_NOT_ALLOWED", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 405, "METHOD_NOT_ALLOWED", servetest.ErrorGoldenMessage)
	})
	pair("writeError 409 ALREADY_EXISTS", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 409, "ALREADY_EXISTS", servetest.ErrorGoldenMessage)
	})
	pair("writeError 412 FAILED_PRECONDITION", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 412, "FAILED_PRECONDITION", servetest.ErrorGoldenMessage)
	})
	pair("writeError 500 INTERNAL", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 500, "INTERNAL", servetest.ErrorGoldenMessage)
	})
	pair("writeErrorReason 404 NOT_FOUND instanceDoesNotExist", func(w http.ResponseWriter, r *http.Request) {
		writeErrorReason(w, 404, "NOT_FOUND", "instanceDoesNotExist", servetest.ErrorGoldenMessage)
	})
	pair("writeErrorReason 409 ALREADY_EXISTS instanceAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeErrorReason(w, 409, "ALREADY_EXISTS", "instanceAlreadyExists", servetest.ErrorGoldenMessage)
	})
	pair("writeMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { writeMethodNotAllowed(w) })
	pair("writeUnsupported", func(w http.ResponseWriter, r *http.Request) { writeUnsupported(w, "what") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
