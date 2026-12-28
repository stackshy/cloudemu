package opensearch

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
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

	codes("Handler.indexResult", func(w http.ResponseWriter, r *http.Request, err error) { new(Handler).indexResult(w, nil, err) })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	reason("Handler.indexResult APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).indexResult(w, nil, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ResourceNotFoundException"})
	})
	reason("Handler.indexResult APIError{Err=AlreadyExists Exception=ResourceAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).indexResult(w, nil, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "ResourceAlreadyExistsException"})
	})
	reason("Handler.indexResult APIError{Err=InvalidArgument Exception=InvalidPaginationTokenException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).indexResult(w, nil, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidPaginationTokenException"})
	})
	reason("Handler.indexResult APIError{Err=InvalidArgument Exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).indexResult(w, nil, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ValidationException"})
	})
	reason("Handler.indexResult APIError{Err=ResourceExhausted Exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).indexResult(w, nil, &driver.APIError{Err: cerrors.New(cerrors.ResourceExhausted, servetest.ErrorGoldenMessage), Exception: "LimitExceededException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ResourceNotFoundException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ResourceAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "ResourceAlreadyExistsException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidPaginationTokenException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidPaginationTokenException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ValidationException"})
	})
	reason("writeErr APIError{Err=ResourceExhausted Exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.ResourceExhausted, servetest.ErrorGoldenMessage), Exception: "LimitExceededException"})
	})
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w) })
	pair("notFoundPath", func(w http.ResponseWriter, r *http.Request) { notFoundPath(w, "path") })
	pair("writeError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, awsjson.ReasonUnknownPath, servetest.ErrorGoldenMessage))
	})
	pair("writeError 405 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
