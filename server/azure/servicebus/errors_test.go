package servicebus

import (
	"flag"
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	sbprov "github.com/stackshy/cloudemu/v2/providers/azure/servicebus"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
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
	ns := mqdriver.AzureNamespaceRef{Subscription: "sub", ResourceGroup: "rg", Name: "golden-ns"}
	sb := sbprov.New(config.NewOptions())

	if _, _, err := sb.PutNamespace(t.Context(), ns, &mqdriver.AzureNamespaceInput{Location: "eastus"}); err != nil {
		t.Fatal(err)
	}

	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeLockError", func(w http.ResponseWriter, r *http.Request, err error) { writeLockError(w, err) })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	pair("azurearm.WriteError 400 BadRequest", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidOperation", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonInvalidOperation, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidRequestContent", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 Conflict", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonConflict, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 413 PayloadTooLarge", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonPayloadTooLarge, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("notImplemented", func(w http.ResponseWriter, r *http.Request) { notImplemented(w) })
	pair("writeAuthRuleNotFound", func(w http.ResponseWriter, r *http.Request) {
		_, err := sb.GetAuthorizationRule(r.Context(), &mqdriver.AzureAuthorizationScope{Namespace: ns}, "name")
		writeErr(w, err)
	})
	pair("writeAuthScopeNotFound", func(w http.ResponseWriter, r *http.Request) {
		_, err := sb.GetAuthorizationRule(r.Context(), &mqdriver.AzureAuthorizationScope{Namespace: ns, Queue: "gone"}, "name")
		writeErr(w, err)
	})
	pair("writeDataPlaneError 400", func(w http.ResponseWriter, r *http.Request) {
		writeDataPlaneError(w, 400, servetest.ErrorGoldenMessage)
	})
	pair("writeDataPlaneError 403", func(w http.ResponseWriter, r *http.Request) {
		writeDataPlaneError(w, 403, servetest.ErrorGoldenMessage)
	})
	pair("writeDataPlaneError 404", func(w http.ResponseWriter, r *http.Request) {
		writeDataPlaneError(w, 404, servetest.ErrorGoldenMessage)
	})
	pair("writeNSNotFound", func(w http.ResponseWriter, r *http.Request) {
		_, err := sb.GetNamespace(r.Context(), mqdriver.AzureNamespaceRef{Subscription: "sub", ResourceGroup: "rg", Name: "name"})
		writeErr(w, err)
	})
	pair("writeTopicNotFound", func(w http.ResponseWriter, r *http.Request) {
		_, err := sb.GetTopic(r.Context(), ns, "name")
		writeErr(w, err)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
