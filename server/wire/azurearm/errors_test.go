package azurearm_test

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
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
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("WriteCErr", func(w http.ResponseWriter, r *http.Request, err error) { azurearm.WriteCErr(w, err) })
	codes("WriteParentNotFound", func(w http.ResponseWriter, r *http.Request, err error) { azurearm.WriteParentNotFound(w, err) })
	pair("WriteChildNotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteChildNotImplemented(w, new(azurearm.ResourcePath))
	})
	pair("WriteError 400 BadRequest", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest, servetest.ErrorGoldenMessage))
	})
	pair("WriteError 400 InvalidParameter", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("WriteError 400 InvalidRequestContent", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, servetest.ErrorGoldenMessage))
	})
	pair("WriteError 404 InvalidResourceType", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType, servetest.ErrorGoldenMessage))
	})
	pair("WriteError 404 ParentResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonParentResourceNotFound, servetest.ErrorGoldenMessage))
	})
	pair("WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("WriteError 409 Conflict", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonConflict, servetest.ErrorGoldenMessage))
	})
	pair("WriteError 409 PreconditionFailed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("WriteError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("WriteExtensionNotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteExtensionNotImplemented(w, new(azurearm.ResourcePath))
	})
	pair("writeStorageXMLError 400 InvalidQueryParameterValue", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteStorageXMLError(w, 400, "InvalidQueryParameterValue", servetest.ErrorGoldenMessage)
	})
	pair("writeStorageXMLError 400 InvalidXmlDocument", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteStorageXMLError(w, 400, "InvalidXmlDocument", servetest.ErrorGoldenMessage)
	})
	pair("writeStorageXMLError 405 UnsupportedHttpVerb", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteStorageXMLError(w, 405, "UnsupportedHttpVerb", servetest.ErrorGoldenMessage)
	})
	pair("writeStorageXMLError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteStorageXMLError(w, 500, "InternalError", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
