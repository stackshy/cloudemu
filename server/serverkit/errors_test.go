package serverkit

import (
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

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

	pair("writeNetErr 400", func(w http.ResponseWriter, r *http.Request) { writeNetErr(w, 400, servetest.ErrorGoldenMessage) })
	pair("writeNetErr 404", func(w http.ResponseWriter, r *http.Request) { writeNetErr(w, 404, servetest.ErrorGoldenMessage) })
	pair("writeNetErr 405", func(w http.ResponseWriter, r *http.Request) { writeNetErr(w, 405, servetest.ErrorGoldenMessage) })
	pair("writeNetErr 500", func(w http.ResponseWriter, r *http.Request) { writeNetErr(w, 500, servetest.ErrorGoldenMessage) })
	pair("writeNetErr 503", func(w http.ResponseWriter, r *http.Request) { writeNetErr(w, 503, servetest.ErrorGoldenMessage) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateRoutingGolden, cases)
}
