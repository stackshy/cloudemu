package vpc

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

	codes("writeAddressErr", func(w http.ResponseWriter, r *http.Request, err error) { writeAddressErr(gcprest.Legacy(w), err) })
	codes("writeNetError", func(w http.ResponseWriter, r *http.Request, err error) { writeNetError(gcprest.Legacy(w), err, false) })
	pair("gcprest.WriteError 400 invalid", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(gcprest.Legacy(w), 400, "invalid", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 400 quotaExceeded", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(gcprest.Legacy(w), 400, "quotaExceeded", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 400 required", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(gcprest.Legacy(w), 400, "required", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 400 resourceInUseByAnotherResource", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(gcprest.Legacy(w), 400, "resourceInUseByAnotherResource", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 404 notFound", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(gcprest.Legacy(w), 404, "notFound", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 405 methodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(gcprest.Legacy(w), 405, "methodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 409 alreadyExists", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(gcprest.Legacy(w), 409, "alreadyExists", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 412 conditionNotMet", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(gcprest.Legacy(w), 412, "conditionNotMet", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 501 notImplemented", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(gcprest.Legacy(w), 501, "notImplemented", servetest.ErrorGoldenMessage)
	})
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
