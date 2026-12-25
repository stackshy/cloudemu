package wsfs

import (
	"flag"
	"net/http"
	"testing"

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
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	pair("wsfsError 400 DIRECTORY_NOT_EMPTY", func(w http.ResponseWriter, r *http.Request) {
		wsfsError(w, 400, "DIRECTORY_NOT_EMPTY", servetest.ErrorGoldenMessage)
	})
	pair("wsfsError 400 INVALID_PARAMETER_VALUE", func(w http.ResponseWriter, r *http.Request) {
		wsfsError(w, 400, "INVALID_PARAMETER_VALUE", servetest.ErrorGoldenMessage)
	})
	pair("wsfsError 400 MALFORMED_REQUEST", func(w http.ResponseWriter, r *http.Request) {
		wsfsError(w, 400, "MALFORMED_REQUEST", servetest.ErrorGoldenMessage)
	})
	pair("wsfsError 400 RESOURCE_ALREADY_EXISTS", func(w http.ResponseWriter, r *http.Request) {
		wsfsError(w, 400, "RESOURCE_ALREADY_EXISTS", servetest.ErrorGoldenMessage)
	})
	pair("wsfsError 404 ENDPOINT_NOT_FOUND", func(w http.ResponseWriter, r *http.Request) {
		wsfsError(w, 404, "ENDPOINT_NOT_FOUND", servetest.ErrorGoldenMessage)
	})
	pair("wsfsError 404 RESOURCE_DOES_NOT_EXIST", func(w http.ResponseWriter, r *http.Request) {
		wsfsError(w, 404, "RESOURCE_DOES_NOT_EXIST", servetest.ErrorGoldenMessage)
	})
	pair("wsfsError 405 INVALID_PARAMETER_VALUE", func(w http.ResponseWriter, r *http.Request) {
		wsfsError(w, 405, "INVALID_PARAMETER_VALUE", servetest.ErrorGoldenMessage)
	})
	pair("wsfsMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { wsfsMethodNotAllowed(w) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
