package cognito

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
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	codes("writeWellKnownError", func(w http.ResponseWriter, r *http.Request, err error) { writeWellKnownError(w, err) })
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=UserNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "UserNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=AliasExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "AliasExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=GroupExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "GroupExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=UsernameExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "UsernameExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=CodeMismatchException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "CodeMismatchException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ExpiredCodeException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ExpiredCodeException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidParameterException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidPasswordException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidPasswordException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=UnsupportedTokenTypeException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "UnsupportedTokenTypeException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=NotAuthorizedException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "NotAuthorizedException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=PasswordResetRequiredException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "PasswordResetRequiredException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=UnsupportedOperationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "UnsupportedOperationException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=UnsupportedUserStateException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "UnsupportedUserStateException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=UserNotConfirmedException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "UserNotConfirmedException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=PermissionDenied Exception=UnauthorizedException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.PermissionDenied, "UnauthorizedException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=NotFound Exception=UserNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.NotFound, "UserNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=AlreadyExists Exception=AliasExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.AlreadyExists, "AliasExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=AlreadyExists Exception=GroupExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.AlreadyExists, "GroupExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=AlreadyExists Exception=UsernameExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.AlreadyExists, "UsernameExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=InvalidArgument Exception=CodeMismatchException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.InvalidArgument, "CodeMismatchException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=InvalidArgument Exception=ExpiredCodeException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.InvalidArgument, "ExpiredCodeException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=InvalidArgument Exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidParameterException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=InvalidArgument Exception=InvalidPasswordException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidPasswordException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=InvalidArgument Exception=UnsupportedTokenTypeException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.InvalidArgument, "UnsupportedTokenTypeException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=FailedPrecondition Exception=NotAuthorizedException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.FailedPrecondition, "NotAuthorizedException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=FailedPrecondition Exception=PasswordResetRequiredException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.FailedPrecondition, "PasswordResetRequiredException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=FailedPrecondition Exception=UnsupportedOperationException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.FailedPrecondition, "UnsupportedOperationException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=FailedPrecondition Exception=UnsupportedUserStateException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.FailedPrecondition, "UnsupportedUserStateException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=FailedPrecondition Exception=UserNotConfirmedException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.FailedPrecondition, "UserNotConfirmedException", servetest.ErrorGoldenMessage))
	})
	reason("writeWellKnownError APIError{Err=PermissionDenied Exception=UnauthorizedException}", func(w http.ResponseWriter, r *http.Request) {
		writeWellKnownError(w, cerrors.NewReason(cerrors.PermissionDenied, "UnauthorizedException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidParameterException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 TooManyRequestsException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Throttled, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 500 InternalErrorException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
