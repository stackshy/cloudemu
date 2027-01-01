package sfn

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
	reason("writeErr APIError{Err=NotFound Exception=ActivityDoesNotExist}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ActivityDoesNotExist", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=ExecutionDoesNotExist}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ExecutionDoesNotExist", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFound", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=StateMachineDoesNotExist}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "StateMachineDoesNotExist", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=TaskDoesNotExist}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "TaskDoesNotExist", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ActivityAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ActivityAlreadyExists", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ExecutionAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ExecutionAlreadyExists", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=StateMachineAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "StateMachineAlreadyExists", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidArn}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidArn", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidDefinition}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidDefinition", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidExecutionInput}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidExecutionInput", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidName}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidName", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidOutput}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidOutput", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidToken}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidToken", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=MissingRequiredParameter}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MissingRequiredParameter", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=TooManyTags}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "TooManyTags", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=ExecutionNotRedrivable}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "ExecutionNotRedrivable", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=StateMachineTypeNotSupported}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "StateMachineTypeNotSupported", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=TaskTimedOut}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "TaskTimedOut", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ConflictException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
