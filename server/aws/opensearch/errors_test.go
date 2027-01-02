package opensearch

import (
	"flag"
	"io"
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
		new(Handler).indexResult(w, nil, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.indexResult APIError{Err=AlreadyExists Exception=ResourceAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).indexResult(w, nil, cerrors.NewReason(cerrors.AlreadyExists, "ResourceAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.indexResult APIError{Err=InvalidArgument Exception=InvalidPaginationTokenException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).indexResult(w, nil, cerrors.NewReason(cerrors.InvalidArgument, "InvalidPaginationTokenException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.indexResult APIError{Err=InvalidArgument Exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).indexResult(w, nil, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.indexResult APIError{Err=ResourceExhausted Exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).indexResult(w, nil, cerrors.NewReason(cerrors.ResourceExhausted, "LimitExceededException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ResourceAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ResourceAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidPaginationTokenException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidPaginationTokenException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=ResourceExhausted Exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "LimitExceededException", servetest.ErrorGoldenMessage))
	})
	codes("writeDataErr", writeDataErr)
	codes("writeDataErr SearchFailure", func(w http.ResponseWriter, r *http.Request, err error) {
		writeDataErr(w, r, cerrors.NewReason(cerrors.GetCode(err), "golden_exception", servetest.ErrorGoldenMessage).WithDetails(driver.SearchFailure{}))
	})

	for _, e := range []*cerrors.Error{
		cerrors.NewReason(cerrors.NotFound, driver.ExResourceNotFound, servetest.ErrorGoldenMessage),
		cerrors.NewReason(cerrors.FailedPrecondition, driver.ExDependencyFailure, servetest.ErrorGoldenMessage),
	} {
		reason("writeDataErr "+e.Reason, func(w http.ResponseWriter, r *http.Request) { writeDataErr(w, r, e) })
	}

	for _, f := range []struct {
		name string
		err  *cerrors.Error
	}{
		{"index exists", driver.NewSearchError(cerrors.AlreadyExists, driver.TypeIndexExists, servetest.ErrorGoldenMessage,
			driver.SearchFailure{Meta: map[string]any{"index": "i"}})},
		{"cause", driver.NewSearchError(cerrors.InvalidArgument, "mapper_parsing_exception", servetest.ErrorGoldenMessage,
			driver.SearchFailure{Cause: &driver.SearchFailureCause{Type: "json_parse_exception", Reason: "why"}})},
		{"shard", driver.NewSearchError(cerrors.Internal, "too_many_clauses", servetest.ErrorGoldenMessage,
			driver.SearchFailure{Shard: true, ShardIndex: "i"})},
	} {
		reason("writeDataErr SearchFailure "+f.name, func(w http.ResponseWriter, r *http.Request) { writeDataErr(w, r, f.err) })
	}

	reason("writeErr DependencyFailureException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.ExDependencyFailure, servetest.ErrorGoldenMessage))
	})
	pair("wrongMethod", func(w http.ResponseWriter, r *http.Request) {
		writeDataErr(w, r, wrongMethod(r, []string{"GET", "PUT"}))
	})
	pair("unsupportedMedia", func(w http.ResponseWriter, r *http.Request) { writeDataErr(w, r, unsupportedMedia(r)) })
	pair("unreadableBody", func(w http.ResponseWriter, r *http.Request) { writeDataErr(w, r, unreadableBody(io.ErrUnexpectedEOF)) })
	pair("unreadableBody too large", func(w http.ResponseWriter, r *http.Request) {
		writeDataErr(w, r, unreadableBody(&http.MaxBytesError{Limit: 1}))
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
