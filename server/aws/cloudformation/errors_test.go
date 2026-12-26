package cloudformation

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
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
	reason("writeErr reason(AlreadyExistsException)", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &cerrors.Error{Reason: "AlreadyExistsException"})
	})
	reason("writeErr reason(ChangeSetNotFound)", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &cerrors.Error{Reason: "ChangeSetNotFound"})
	})
	reason("writeErr reason(InsufficientCapabilitiesException)", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &cerrors.Error{Reason: "InsufficientCapabilitiesException"})
	})
	reason("writeErr reason(InvalidChangeSetStatus)", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &cerrors.Error{Reason: "InvalidChangeSetStatus"})
	})
	reason("writeErr reason(LimitExceededException)", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &cerrors.Error{Reason: "LimitExceededException"})
	})
	reason("writeErr reason(TokenAlreadyExistsException)", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &cerrors.Error{Reason: "TokenAlreadyExistsException"})
	})
	pair("awsquery.WriteQueryError 400 AlreadyExistsException", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "AlreadyExistsException", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "InvalidAction", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 ValidationError", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "ValidationError", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 500, "InternalFailure", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
