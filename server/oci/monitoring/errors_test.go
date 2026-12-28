package monitoring

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("ocirest.WriteError 404 NotAuthorizedOrNotFound", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("ocirest.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteDriverError(w, r, cerrors.NewReason(cerrors.Unimplemented, ocirest.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("ocirest.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("writeMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { writeMethodNotAllowed(w, r) })
	pair("writeNotFound", func(w http.ResponseWriter, r *http.Request) { writeNotFound(w, r) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
