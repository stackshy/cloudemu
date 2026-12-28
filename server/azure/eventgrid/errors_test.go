package eventgrid

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidParameter", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidRequest", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequest, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 LocationRequired", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 401 Unauthorized", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unauthenticated, azurearm.ReasonUnauthorized, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 403 Forbidden", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.PermissionDenied, azurearm.ReasonForbidden, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 NotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 ParentResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonParentResourceNotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 413 RequestEntityTooLarge", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonRequestEntityTooLarge, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("writeChildNotFound", func(w http.ResponseWriter, r *http.Request) { writeChildNotFound(w, "typ", "id") })
	pair("writeMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { writeMethodNotAllowed(w) })
	pair("writeNamespaceNotFound", func(w http.ResponseWriter, r *http.Request) { writeNamespaceNotFound(w, new(nsPath)) })
	pair("writeParentNotFound", func(w http.ResponseWriter, r *http.Request) { writeParentNotFound(w, "childType", "parentID") })
	pair("writePublishUnauthorized", func(w http.ResponseWriter, r *http.Request) {
		// The authenticate stage refuses the publisher through the route's codec.
		NewPublishHandler(nil).Routes()[0].Codec.WriteError(w, r, cerrors.NewReason(cerrors.Unauthenticated, azurearm.ReasonUnauthorized,
			"Request must contain one of the following authorization signature: aeg-sas-token, aeg-sas-key."))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
