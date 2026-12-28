package eventgrid

import (
	"flag"
	"net/http"
	"testing"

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
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	pair("azurearm.WriteError 400 BadRequest", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "BadRequest", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 400 InvalidParameter", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "InvalidParameter", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "InvalidPath", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 400 InvalidRequest", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "InvalidRequest", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 400 LocationRequired", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "LocationRequired", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 401 Unauthorized", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 401, "Unauthorized", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 403 Forbidden", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 403, "Forbidden", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 NotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "NotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 ParentResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "ParentResourceNotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "ResourceNotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 413 RequestEntityTooLarge", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 413, "RequestEntityTooLarge", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})
	pair("writeChildNotFound", func(w http.ResponseWriter, r *http.Request) { writeChildNotFound(w, "typ", "id") })
	pair("writeMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { writeMethodNotAllowed(w) })
	pair("writeNamespaceNotFound", func(w http.ResponseWriter, r *http.Request) { writeNamespaceNotFound(w, new(nsPath)) })
	pair("writeParentNotFound", func(w http.ResponseWriter, r *http.Request) { writeParentNotFound(w, "childType", "parentID") })
	pair("writePublishUnauthorized", func(w http.ResponseWriter, r *http.Request) { writePublishUnauthorized(w) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
