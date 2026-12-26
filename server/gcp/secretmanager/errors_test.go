package secretmanager

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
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

	codes("writePreconditionErr", func(w http.ResponseWriter, r *http.Request, err error) { writePreconditionErr(w, err) })
	codes("writeSecretErr", func(w http.ResponseWriter, r *http.Request, err error) { writeSecretErr(w, err) })
	reason("writePreconditionErr GCPSecretPreconditionError{}", func(w http.ResponseWriter, r *http.Request) {
		writePreconditionErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCPReasonEtagMismatch, servetest.ErrorGoldenMessage))
	})
	reason("writeSecretErr GCPSecretPreconditionError{}", func(w http.ResponseWriter, r *http.Request) {
		writeSecretErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCPReasonEtagMismatch, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 400 badRequest", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(w, 400, "badRequest", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 400 failedPrecondition", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(w, 400, "failedPrecondition", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 400 invalid", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(w, 400, "invalid", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 400 invalidArgument", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(w, 400, "invalidArgument", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 404 notFound", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(w, 404, "notFound", servetest.ErrorGoldenMessage)
	})
	pair("writeUnsupported", func(w http.ResponseWriter, r *http.Request) { writeUnsupported(w) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
