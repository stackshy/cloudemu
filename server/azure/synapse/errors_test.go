package synapse

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	synprov "github.com/stackshy/cloudemu/v2/providers/azure/synapse"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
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

	ws := driver.WorkspaceRef{Subscription: "sub", ResourceGroup: "rg", Name: "golden-ws"}
	syn := synprov.New()

	if _, _, err := syn.CreateOrUpdateWorkspace(t.Context(), ws, &driver.WorkspaceInput{Location: "eastus"}); err != nil {
		t.Fatal(err)
	}

	for _, code := range []cerrors.Code{
		cerrors.NotFound, cerrors.AlreadyExists, cerrors.InvalidArgument, cerrors.FailedPrecondition, cerrors.PermissionDenied,
		cerrors.Throttled, cerrors.Internal, cerrors.Unimplemented, cerrors.ResourceExhausted, cerrors.Unavailable,
		cerrors.Unauthenticated, cerrors.Aborted,
	} {
		add(servetest.ErrorSectionCodes, "writeErr "+code.String(), func(w http.ResponseWriter, _ *http.Request) {
			writeErr(w, cerrors.New(code, servetest.ErrorGoldenMessage))
		})
	}

	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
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
	pair("writeBigDataPoolNotFound", func(w http.ResponseWriter, r *http.Request) {
		_, err := syn.GetBigDataPool(r.Context(), ws, "name")
		writeErr(w, err)
	})
	pair("writeIntRuntimeNotFound", func(w http.ResponseWriter, r *http.Request) {
		_, err := syn.GetIntegrationRuntime(r.Context(), ws, "name")
		writeErr(w, err)
	})
	pair("writeParentNotFound", func(w http.ResponseWriter, r *http.Request) {
		_, err := syn.GetSQLPool(r.Context(), driver.WorkspaceRef{Subscription: "sub", ResourceGroup: "rg", Name: "ws"}, "name")
		writeErr(w, err)
	})
	pair("writeSQLPoolNotFound", func(w http.ResponseWriter, r *http.Request) {
		_, err := syn.GetSQLPool(r.Context(), ws, "name")
		writeErr(w, err)
	})
	pair("writeWorkspaceNotFound", func(w http.ResponseWriter, r *http.Request) {
		_, err := syn.GetWorkspace(r.Context(), driver.WorkspaceRef{Subscription: "sub", ResourceGroup: "rg", Name: "name"})
		writeErr(w, err)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
