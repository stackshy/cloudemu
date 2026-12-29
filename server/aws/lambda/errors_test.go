package lambda

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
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
	codes("writeProvisionedConcurrencyNotFound", func(w http.ResponseWriter, r *http.Request, err error) { writeProvisionedConcurrencyNotFound(w, err) })
	pair("http.Error 501", func(w http.ResponseWriter, r *http.Request) { http.Error(w, servetest.ErrorGoldenMessage, 501) })
	pair("writeError 400 InvalidParameterValueException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidRequestContentException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidRequestContentException", servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 CodeSigningConfigNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "CodeSigningConfigNotFoundException", servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 ProvisionedConcurrencyConfigNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ProvisionedConcurrencyConfigNotFoundException", servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeError 405 InvalidRequestException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("writeError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, reasonCodeSigningMethod, servetest.ErrorGoldenMessage))
	})
	pair("writeError 409 ResourceConflictException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("writeError 412 PreconditionFailedException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("writeError 413 RequestEntityTooLargeException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, awsjson.ReasonTooLarge, servetest.ErrorGoldenMessage))
	})
	pair("writeError 500 ServiceException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("writeError 501 InvalidRequestException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonNotSupported, servetest.ErrorGoldenMessage))
	})
	pair("writeFunctionURLForbidden", func(w http.ResponseWriter, r *http.Request) { writeFunctionURLForbidden(w) })
	pair("writeThrottle", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Throttled, "ReservedFunctionConcurrentInvocationLimitExceeded", servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
