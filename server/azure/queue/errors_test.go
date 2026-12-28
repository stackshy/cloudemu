package queue

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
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
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	pair("writeError 400 InvalidInput", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "InvalidInput", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 InvalidQueryParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "InvalidQueryParameterValue", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 InvalidResourceName", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "InvalidResourceName", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 InvalidUri", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "InvalidUri", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 InvalidXmlDocument", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "InvalidXmlDocument", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 OutOfRangeInput", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "OutOfRangeInput", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 OutOfRangeQueryParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "OutOfRangeQueryParameterValue", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 MessageNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "MessageNotFound", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 QueueNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "QueueNotFound", servetest.ErrorGoldenMessage)
	})
	pair("writeError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("writeError 409 QueueAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 409, "QueueAlreadyExists", servetest.ErrorGoldenMessage)
	})
	pair("writeError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 500, "InternalError", servetest.ErrorGoldenMessage)
	})
	pair("writeError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
