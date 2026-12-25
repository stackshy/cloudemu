package route53resolver

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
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
	reason("writeErr TypedError{Err=InvalidArgument Exception=InvalidNextTokenException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.TypedError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidNextTokenException"})
	})
	reason("writeErr TypedError{Err=InvalidArgument Exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.TypedError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ValidationException"})
	})
	reason("writeErr TypedError{Err=FailedPrecondition Exception=ConflictException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.TypedError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "ConflictException"})
	})
	reason("writeErr TypedError{Err=FailedPrecondition Exception=ResourceInUseException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.TypedError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "ResourceInUseException"})
	})
	pair("awsjson.WriteError 400 AccessDeniedException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "AccessDeniedException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 InvalidParameterException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "InvalidParameterException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 InvalidRequestException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "InvalidRequestException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceExistsException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceExistsException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ThrottlingException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ThrottlingException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 InternalServiceErrorException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "InternalServiceErrorException", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
