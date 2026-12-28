package wafv2

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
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
	reason("writeErr APIError{Err=NotFound Exception=WAFNonexistentItemException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "WAFNonexistentItemException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=WAFDuplicateItemException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "WAFDuplicateItemException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=WAFInvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "WAFInvalidParameterException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=WAFInvalidPermissionPolicyException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "WAFInvalidPermissionPolicyException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=WAFLimitsExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "WAFLimitsExceededException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=WAFAssociatedItemException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "WAFAssociatedItemException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=WAFOptimisticLockException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "WAFOptimisticLockException"})
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 WAFDuplicateItemException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "WAFDuplicateItemException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 WAFInvalidParameterException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "WAFInvalidParameterException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 WAFNonexistentItemException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "WAFNonexistentItemException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 WAFOptimisticLockException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "WAFOptimisticLockException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 WAFInternalErrorException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "WAFInternalErrorException", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
