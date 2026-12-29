package glue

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
	reason("writeErr APIError{Err=NotFound Exception=EntityNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "EntityNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=SchemaVersionNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "SchemaVersionNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=AlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "AlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidInputException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidInputException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=ConcurrentModificationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "ConcurrentModificationException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=ConditionCheckFailureException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "ConditionCheckFailureException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=CrawlerNotRunningException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "CrawlerNotRunningException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=VersionMismatchException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "VersionMismatchException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=ResourceExhausted Exception=ResourceNumberLimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "ResourceNumberLimitExceededException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 AlreadyExistsException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ConcurrentModificationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 EntityNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidInputException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ResourceNumberLimitExceededException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.ResourceExhausted, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 500 InternalServiceException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
