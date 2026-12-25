package bedrockagent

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

	codes("writeDeleted", func(w http.ResponseWriter, r *http.Request, err error) { writeDeleted(w, err) })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w) })
	pair("notFound", func(w http.ResponseWriter, r *http.Request) { notFound(w, "p") })
	pair("writeError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "ValidationException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 402 ServiceQuotaExceededException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 402, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 403 AccessDeniedException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 403, "AccessDeniedException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 405 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 405, "ValidationException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 409 ConflictException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 409, "ConflictException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 429 ThrottlingException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 429, "ThrottlingException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 500 InternalServerException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 500, "InternalServerException", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
