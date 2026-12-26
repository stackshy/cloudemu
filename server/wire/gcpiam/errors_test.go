package gcpiam

import (
	"flag"
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// TestErrorsGolden pins every explicit (status, code) pair this package passes
// to a writer. Errors of the store go through gcprest.WriteCErr.
func TestErrorsGolden(t *testing.T) {
	var cases []servetest.ErrorCase

	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		cases = append(cases, servetest.ErrorCase{Section: servetest.ErrorSectionPairs, Name: name, Write: write})
	}

	pair("gcprest.WriteError 404 notFound", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(w, 404, "notFound", servetest.ErrorGoldenMessage)
	})
	pair("gcprest.WriteError 405 methodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteError(w, 405, "methodNotAllowed", servetest.ErrorGoldenMessage)
	})
	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
