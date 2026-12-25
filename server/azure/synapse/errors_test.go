package synapse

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

	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "InvalidPath", servetest.ErrorGoldenMessage)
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
	pair("writeBigDataPoolNotFound", func(w http.ResponseWriter, r *http.Request) { writeBigDataPoolNotFound(w, "name") })
	pair("writeIntRuntimeNotFound", func(w http.ResponseWriter, r *http.Request) { writeIntRuntimeNotFound(w, "name") })
	pair("writeParentNotFound", func(w http.ResponseWriter, r *http.Request) { writeParentNotFound(w, "ws") })
	pair("writeSQLPoolNotFound", func(w http.ResponseWriter, r *http.Request) { writeSQLPoolNotFound(w, "name") })
	pair("writeWorkspaceNotFound", func(w http.ResponseWriter, r *http.Request) { writeWorkspaceNotFound(w, "name") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
