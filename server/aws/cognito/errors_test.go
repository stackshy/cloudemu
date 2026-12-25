package cognito

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/cognito/driver"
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
	codes("writeWellKnownError", func(w http.ResponseWriter, r *http.Request, err error) { writeWellKnownError(w, err) })
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ResourceNotFoundException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=UserNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "UserNotFoundException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=AliasExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "AliasExistsException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=GroupExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "GroupExistsException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=UsernameExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "UsernameExistsException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=CodeMismatchException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "CodeMismatchException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ExpiredCodeException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ExpiredCodeException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidParameterException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidPasswordException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidPasswordException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=UnsupportedTokenTypeException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "UnsupportedTokenTypeException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=NotAuthorizedException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "NotAuthorizedException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=PasswordResetRequiredException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "PasswordResetRequiredException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=UnsupportedOperationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "UnsupportedOperationException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=UnsupportedUserStateException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "UnsupportedUserStateException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=UserNotConfirmedException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "UserNotConfirmedException"})
	})
	reason("writeErr APIError{Err=PermissionDenied Exception=UnauthorizedException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.PermissionDenied, servetest.ErrorGoldenMessage), Exception: "UnauthorizedException"})
	})
	reason("writeWellKnownError APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ResourceNotFoundException"})
	})
	reason("writeWellKnownError APIError{Err=NotFound Exception=UserNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "UserNotFoundException"})
	})
	reason("writeWellKnownError APIError{Err=AlreadyExists Exception=AliasExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "AliasExistsException"})
	})
	reason("writeWellKnownError APIError{Err=AlreadyExists Exception=GroupExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "GroupExistsException"})
	})
	reason("writeWellKnownError APIError{Err=AlreadyExists Exception=UsernameExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "UsernameExistsException"})
	})
	reason("writeWellKnownError APIError{Err=InvalidArgument Exception=CodeMismatchException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "CodeMismatchException"})
	})
	reason("writeWellKnownError APIError{Err=InvalidArgument Exception=ExpiredCodeException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ExpiredCodeException"})
	})
	reason("writeWellKnownError APIError{Err=InvalidArgument Exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidParameterException"})
	})
	reason("writeWellKnownError APIError{Err=InvalidArgument Exception=InvalidPasswordException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidPasswordException"})
	})
	reason("writeWellKnownError APIError{Err=InvalidArgument Exception=UnsupportedTokenTypeException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "UnsupportedTokenTypeException"})
	})
	reason("writeWellKnownError APIError{Err=FailedPrecondition Exception=NotAuthorizedException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "NotAuthorizedException"})
	})
	reason("writeWellKnownError APIError{Err=FailedPrecondition Exception=PasswordResetRequiredException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "PasswordResetRequiredException"})
	})
	reason("writeWellKnownError APIError{Err=FailedPrecondition Exception=UnsupportedOperationException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "UnsupportedOperationException"})
	})
	reason("writeWellKnownError APIError{Err=FailedPrecondition Exception=UnsupportedUserStateException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "UnsupportedUserStateException"})
	})
	reason("writeWellKnownError APIError{Err=FailedPrecondition Exception=UserNotConfirmedException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "UserNotConfirmedException"})
	})
	reason("writeWellKnownError APIError{Err=PermissionDenied Exception=UnauthorizedException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, &driver.APIError{Err: cerrors.New(cerrors.PermissionDenied, servetest.ErrorGoldenMessage), Exception: "UnauthorizedException"})
	})
	pair("awsjson.WriteError 400 InvalidParameterException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "InvalidParameterException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 TooManyRequestsException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "TooManyRequestsException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 InternalErrorException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "InternalErrorException", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
