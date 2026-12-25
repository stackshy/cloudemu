package objectstorage

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/oci/objectstorage"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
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

	codes("writeDriverError", func(w http.ResponseWriter, r *http.Request, err error) { writeDriverError(w, r, err) })
	reason("writeDriverError ServiceError{Code=BucketNotFound Err=NotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverError(w, r, &objectstorage.ServiceError{Code: "BucketNotFound", Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage)})
	})
	reason("writeDriverError ServiceError{Code=ObjectNotFound Err=NotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverError(w, r, &objectstorage.ServiceError{Code: "ObjectNotFound", Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage)})
	})
	reason("writeDriverError ServiceError{Code=BucketAlreadyExists Err=AlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverError(w, r, &objectstorage.ServiceError{Code: "BucketAlreadyExists", Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage)})
	})
	reason("writeDriverError ServiceError{Code=BucketNotEmpty Err=FailedPrecondition}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverError(w, r, &objectstorage.ServiceError{Code: "BucketNotEmpty", Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage)})
	})
	reason("writeDriverError ServiceError{Code=IfMatchFailed Err=FailedPrecondition}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverError(w, r, &objectstorage.ServiceError{Code: "IfMatchFailed", Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage)})
	})
	reason("writeDriverError ServiceError{Code=IfNoneMatchFailed Err=FailedPrecondition}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverError(w, r, &objectstorage.ServiceError{Code: "IfNoneMatchFailed", Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage)})
	})
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w, r) })
	pair("ocirest.WriteError 400 InvalidParameter", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 400, "InvalidParameter", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 403 NotAuthenticated", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 403, "NotAuthenticated", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 404 NotAuthorizedOrNotFound", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 404, "NotAuthorizedOrNotFound", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 412 IfMatchFailed", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 412, "IfMatchFailed", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 413 InvalidParameter", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 413, "InvalidParameter", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 416 InvalidRange", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 416, "InvalidRange", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
