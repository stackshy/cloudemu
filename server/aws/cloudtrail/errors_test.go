package cloudtrail

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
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
	reason("writeErr APIError{Err=NotFound Exception=ChannelNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ChannelNotFoundException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=EventDataStoreNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "EventDataStoreNotFoundException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=ImportNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ImportNotFoundException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=QueryIdNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "QueryIdNotFoundException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ResourceNotFoundException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourcePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "ResourcePolicyNotFoundException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=TrailNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "TrailNotFoundException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ChannelAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "ChannelAlreadyExistsException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=EventDataStoreAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "EventDataStoreAlreadyExistsException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=TrailAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "TrailAlreadyExistsException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ChannelARNInvalidException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ChannelARNInvalidException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=CloudTrailARNInvalidException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "CloudTrailARNInvalidException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=EventDataStoreARNInvalidException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "EventDataStoreARNInvalidException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidParameterException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidTrailNameException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidTrailNameException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=S3BucketDoesNotExistException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "S3BucketDoesNotExistException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=EventDataStoreTerminationProtectedException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "EventDataStoreTerminationProtectedException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=InvalidEventDataStoreStatusException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "InvalidEventDataStoreStatusException"})
	})
	pair("awsjson.WriteError 400 ConflictException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ConflictException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 InvalidParameterException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "InvalidParameterException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceAlreadyExistsException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceAlreadyExistsException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 InternalFailureException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "InternalFailureException", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
