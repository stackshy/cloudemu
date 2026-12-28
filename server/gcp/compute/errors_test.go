package compute

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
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

	codes("Handler.finishInstanceOp", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).finishInstanceOp(w, r, err)
	})
	codes("conflictIfExists", func(w http.ResponseWriter, r *http.Request, err error) {
		conflictIfExists(w, err, servetest.ErrorGoldenMessage)
	})
	codes("writeStateErr", func(w http.ResponseWriter, r *http.Request, err error) { writeStateErr(w, err) })
	pair("gcprest.WriteError 400 conditionNotMet", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(gcprest.Legacy(w), cerrors.NewReason(cerrors.FailedPrecondition, gcprest.ReasonStateNotMet, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 400 invalid", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(gcprest.Legacy(w), cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 400 required", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(gcprest.Legacy(w), cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonRequired, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 400 resourceInUseByAnotherResource", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(gcprest.Legacy(w), cerrors.NewReason(cerrors.FailedPrecondition, gcprest.ReasonResourceInUse, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 403 forbidden", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(gcprest.Legacy(w), cerrors.New(cerrors.PermissionDenied, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 404 notFound", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(gcprest.Legacy(w), cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 409 alreadyExists", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(gcprest.Legacy(w), cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 412 conditionNotMet", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(gcprest.Legacy(w), cerrors.NewReason(cerrors.Aborted, gcprest.ReasonConditionNotMet, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 500 internalError", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(gcprest.Legacy(w), cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 501 notImplemented", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(gcprest.Legacy(w), cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("scopeNotFound", func(w http.ResponseWriter, r *http.Request) { scopeNotFound(w, gcprest.ResourcePath{}) })
	pair("writeImageFamilyNotFound", func(w http.ResponseWriter, r *http.Request) { writeImageFamilyNotFound(w, gcprest.ResourcePath{}) })
	pair("writeNotImplemented", func(w http.ResponseWriter, r *http.Request) { writeNotImplemented(w, "what") })
	pair("writeOperationNotFound", func(w http.ResponseWriter, r *http.Request) { writeOperationNotFound(w, "name") })
	pair("writeResourceNotFound", func(w http.ResponseWriter, r *http.Request) { writeResourceNotFound(w, "path") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
