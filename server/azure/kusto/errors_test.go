package kusto

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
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

	codes("writeMgmtError", func(w http.ResponseWriter, r *http.Request, err error) { writeMgmtError(w, err) })
	add(servetest.ErrorSectionReasons, "writeMgmtError "+driver.ReasonEntityNotFound, func(w http.ResponseWriter, r *http.Request) {
		writeMgmtError(w, cerrors.NewReason(cerrors.NotFound, driver.ReasonEntityNotFound, servetest.ErrorGoldenMessage))
	})
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidRequestContent", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 InvalidResourceLocation", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonInvalidResourceLocation, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("writeDataError 400 BadRequest", func(w http.ResponseWriter, r *http.Request) {
		writeDataError(w, 400, "BadRequest", servetest.ErrorGoldenMessage)
	})
	pair("writeDataError 400 BadRequest_EntityNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeDataError(w, 400, "BadRequest_EntityNotFound", servetest.ErrorGoldenMessage)
	})
	pair("writeDataError 404 EntityNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeDataError(w, 404, "EntityNotFound", servetest.ErrorGoldenMessage)
	})
	pair("writeDataError 404 PathNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeDataError(w, 404, "PathNotFound", servetest.ErrorGoldenMessage)
	})
	pair("writeDataError 409 EntityAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeDataError(w, 409, "EntityAlreadyExists", servetest.ErrorGoldenMessage)
	})
	pair("writeDataError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		writeDataError(w, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
