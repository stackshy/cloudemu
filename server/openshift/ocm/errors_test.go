package ocm

import (
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	"github.com/stackshy/cloudemu/v2/server/wire/ocmrest"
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
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeCErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCErr(w, err) })
	pair("writeOCMError 405 \"method not allowed\"", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, ocmrest.ReasonMethodNotAllowed, "method not allowed"))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}

// TestErrorReason: the reason of an OCM error is the text rosa prints, without
// the emulator's code or component name.
func TestErrorReason(t *testing.T) {
	rec := httptest.NewRecorder()
	New(ocm.New(config.NewOptions())).ServeHTTP(rec,
		httptest.NewRequest(http.MethodGet, "/api/clusters_mgmt/v1/clusters/nope", http.NoBody))

	var body struct {
		Reason string `json:"reason"`
	}

	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}

	if want := "Cluster 'nope' not found"; rec.Code != http.StatusNotFound || body.Reason != want {
		t.Fatalf("status %d, reason %q, want 404 %q", rec.Code, body.Reason, want)
	}
}
