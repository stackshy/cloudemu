package timestreamwrite

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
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
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ResourceNotFoundException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "ConflictException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ValidationException"})
	})
	reason("writeErr APIError{Err=Throttled Exception=ThrottlingException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.Throttled, servetest.ErrorGoldenMessage), Exception: "ThrottlingException"})
	})
	reason("writeErr RejectedRecordsError{}", func(w http.ResponseWriter, r *http.Request) { writeErr(w, &driver.RejectedRecordsError{}) })
	pair("awsjson.WriteError 400 ConflictException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ConflictException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ValidationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 InternalServerException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "InternalServerException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteErrorFields 400 RejectedRecordsException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteErrorFields(w, 400, "RejectedRecordsException", servetest.ErrorGoldenMessage, nil)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
