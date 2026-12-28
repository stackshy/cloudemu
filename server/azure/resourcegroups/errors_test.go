package resourcegroups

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

	pair("azurearm.WriteError 400 InvalidResourceGroupName", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "InvalidResourceGroupName", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 400 LocationNotAvailableForResourceGroup", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "LocationNotAvailableForResourceGroup", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 400 LocationRequired", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 400, "LocationRequired", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 NotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "NotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 404 ResourceGroupNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 404, "ResourceGroupNotFound", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("azurearm.WriteError 409 InvalidResourceGroupLocation", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, 409, "InvalidResourceGroupLocation", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
