package storageaccount

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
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
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeContainerErr", func(w http.ResponseWriter, r *http.Request, err error) { writeContainerErr(w, err) })
	codes("writeCreateError", func(w http.ResponseWriter, r *http.Request, err error) {
		writeCreateError(w, err, "name", "subscription")
	})
	reason("writeCreateError AccountExistsError{}", func(w http.ResponseWriter, r *http.Request) {
		writeCreateError(w, cerrors.NewReason(cerrors.AlreadyExists, driver.AzureReasonAccountExists, servetest.ErrorGoldenMessage).WithDetails(driver.AzureAccountOwner{}), "name", "subscription")
	})
	pair("azurearm.WriteChildNotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteChildNotImplemented(w, new(azurearm.ResourcePath))
	})
	pair("azurearm.WriteError 400 AccountNameInvalid", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonAccountNameInvalid, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 ContainerOperationFailure", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonContainerOperationFailure, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidRequestContent", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidValuesForRequestParameters", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidValuesForRequestParameters, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 MissingRequiredParameter", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonMissingRequiredParameter, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 OutOfRangeInput", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonOutOfRangeInput, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 QueueNameInvalid", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonQueueNameInvalid, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 ContainerNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonContainerNotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 ManagementPolicyNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonManagementPolicyNotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 QueueNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonQueueNotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 TableNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonTableNotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 StorageAccountAlreadyTaken", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.AlreadyExists, azurearm.ReasonStorageAccountAlreadyTaken, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 StorageAccountInAnotherResourceGroup", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonStorageAccountInAnotherResourceGroup, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteExtensionNotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteExtensionNotImplemented(w, new(azurearm.ResourcePath))
	})
	pair("writePolicyNotFound", func(w http.ResponseWriter, r *http.Request) { writePolicyNotFound(w, new(azurearm.ResourcePath)) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
