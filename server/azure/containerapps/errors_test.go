package containerapps

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/azure/containerapps"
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
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeEnvironmentErr", func(w http.ResponseWriter, r *http.Request, err error) { writeEnvironmentErr(w, err) })
	codes("writeJobErr", func(w http.ResponseWriter, r *http.Request, err error) {
		writeJobErr(w, new(azurearm.ResourcePath), err)
	})
	codes("writePutErr", func(w http.ResponseWriter, r *http.Request, err error) { writePutErr(w, err) })
	reason("writeEnvironmentErr containerapps.ErrLocationMismatch", func(w http.ResponseWriter, r *http.Request) {
		writeEnvironmentErr(w, containerapps.ErrLocationMismatch)
	})
	reason("writePutErr containerapps.ErrLocationMismatch", func(w http.ResponseWriter, r *http.Request) { writePutErr(w, containerapps.ErrLocationMismatch) })
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "InvalidPath", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 JobExecutionNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "JobExecutionNotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 ManagedEnvironmentNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "ManagedEnvironmentNotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "ResourceNotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 409 InvalidResourceLocation", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 409, "InvalidResourceLocation", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 409 ManagedEnvironmentHasContainerApps", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 409, "ManagedEnvironmentHasContainerApps", servetest.ErrorGoldenMessage)
	})
	pair("writeMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { writeMethodNotAllowed(w) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
