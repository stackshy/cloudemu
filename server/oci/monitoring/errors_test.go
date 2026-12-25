package monitoring

import (
	"flag"
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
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

	pair("ocirest.WriteError 400 InvalidParameter", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 400, "InvalidParameter", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 404 NotAuthorizedOrNotFound", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 404, "NotAuthorizedOrNotFound", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})
	pair("writeMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { writeMethodNotAllowed(w, r) })
	pair("writeNotFound", func(w http.ResponseWriter, r *http.Request) { writeNotFound(w, r) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
