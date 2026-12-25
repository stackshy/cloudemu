package acr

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

	codes("writeCErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCErr(w, err) })
	codes("writeDeleteStatus", func(w http.ResponseWriter, r *http.Request, err error) { writeDeleteStatus(w, err) })
	pair("armMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { armMethodNotAllowed(w) })
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "InvalidPath", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})
	pair("writeErr 400 INVALID_REQUEST", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 400, "INVALID_REQUEST", servetest.ErrorGoldenMessage)
	})
	pair("writeErr 401 UNAUTHORIZED", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 401, "UNAUTHORIZED", servetest.ErrorGoldenMessage)
	})
	pair("writeErr 404 MANIFEST_UNKNOWN", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 404, "MANIFEST_UNKNOWN", servetest.ErrorGoldenMessage)
	})
	pair("writeErr 404 NAME_UNKNOWN", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 404, "NAME_UNKNOWN", servetest.ErrorGoldenMessage)
	})
	pair("writeErr 404 TAG_UNKNOWN", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 404, "TAG_UNKNOWN", servetest.ErrorGoldenMessage)
	})
	pair("writeErr 405 UNSUPPORTED", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 405, "UNSUPPORTED", servetest.ErrorGoldenMessage)
	})
	pair("writeErr 409 DENIED", func(w http.ResponseWriter, r *http.Request) { writeErr(w, 409, "DENIED", servetest.ErrorGoldenMessage) })
	pair("writeErr 500 INTERNAL", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 500, "INTERNAL", servetest.ErrorGoldenMessage)
	})
	pair("writeErr 501 UNSUPPORTED", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 501, "UNSUPPORTED", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
