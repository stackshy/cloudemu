package azurearm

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
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("WriteCErr", func(w http.ResponseWriter, r *http.Request, err error) { WriteCErr(w, err) })
	codes("WriteParentNotFound", func(w http.ResponseWriter, r *http.Request, err error) { WriteParentNotFound(w, err) })
	pair("WriteChildNotImplemented", func(w http.ResponseWriter, r *http.Request) { WriteChildNotImplemented(w, new(ResourcePath)) })
	pair("WriteError 400 BadRequest", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 400, "BadRequest", servetest.ErrorGoldenMessage)
	})
	pair("WriteError 400 InvalidParameter", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 400, "InvalidParameter", servetest.ErrorGoldenMessage)
	})
	pair("WriteError 400 InvalidRequestContent", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 400, "InvalidRequestContent", servetest.ErrorGoldenMessage)
	})
	pair("WriteError 404 InvalidResourceType", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 404, "InvalidResourceType", servetest.ErrorGoldenMessage)
	})
	pair("WriteError 404 ParentResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 404, "ParentResourceNotFound", servetest.ErrorGoldenMessage)
	})
	pair("WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 404, "ResourceNotFound", servetest.ErrorGoldenMessage)
	})
	pair("WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("WriteError 409 Conflict", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 409, "Conflict", servetest.ErrorGoldenMessage)
	})
	pair("WriteError 409 PreconditionFailed", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 409, "PreconditionFailed", servetest.ErrorGoldenMessage)
	})
	pair("WriteError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 500, "InternalError", servetest.ErrorGoldenMessage)
	})
	pair("WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})
	pair("WriteExtensionNotImplemented", func(w http.ResponseWriter, r *http.Request) { WriteExtensionNotImplemented(w, new(ResourcePath)) })
	pair("writeStorageXMLError 400 InvalidQueryParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeStorageXMLError(w, 400, "InvalidQueryParameterValue", servetest.ErrorGoldenMessage)
	})
	pair("writeStorageXMLError 400 InvalidXmlDocument", func(w http.ResponseWriter, r *http.Request) {
		writeStorageXMLError(w, 400, "InvalidXmlDocument", servetest.ErrorGoldenMessage)
	})
	pair("writeStorageXMLError 405 UnsupportedHttpVerb", func(w http.ResponseWriter, r *http.Request) {
		writeStorageXMLError(w, 405, "UnsupportedHttpVerb", servetest.ErrorGoldenMessage)
	})
	pair("writeStorageXMLError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeStorageXMLError(w, 500, "InternalError", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
