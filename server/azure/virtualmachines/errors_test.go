package virtualmachines

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	driverpkg "github.com/stackshy/cloudemu/v2/services/networking/driver"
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

	codes("baseAvailabilitySet", func(w http.ResponseWriter, r *http.Request, err error) {
		baseAvailabilitySet(w, "method", azurearm.ResourcePath{}, new(availabilitySetRequest), new(driver.AzureAvailabilitySet), err)
	})
	codes("baseDiskEncryptionSet", func(w http.ResponseWriter, r *http.Request, err error) {
		baseDiskEncryptionSet(w, "method", azurearm.ResourcePath{}, new(desRequest), new(driver.AzureDiskEncryptionSet), err)
	})
	codes("writeAsyncDelete", func(w http.ResponseWriter, r *http.Request, err error) {
		writeAsyncDelete(w, r, err, "conflictCode")
	})
	codes("writeDeleteResult", func(w http.ResponseWriter, r *http.Request, err error) { writeDeleteResult(w, err, "conflictCode") })
	codes("writeDeleteResult(OperationNotAllowed)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeDeleteResult(w, err, "OperationNotAllowed")
	})
	codes("writePutErr", func(w http.ResponseWriter, r *http.Request, err error) { writePutErr(w, err) })
	codes("writeVMPutErr", func(w http.ResponseWriter, r *http.Request, err error) { writeVMPutErr(w, "subscription", err) })
	reason("writeVMPutErr AzureNICInUseError{}", func(w http.ResponseWriter, r *http.Request) {
		writeVMPutErr(w, "subscription", driverpkg.AzureNICInUse(driverpkg.AzureNICHolder{}))
	})
	reason("writeVMPutErr "+driverpkg.AzureReasonNICNotFound, func(w http.ResponseWriter, r *http.Request) {
		writeVMPutErr(w, "subscription",
			cerrors.NewReason(cerrors.InvalidArgument, driverpkg.AzureReasonNICNotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteChildNotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteChildNotImplemented(w, new(azurearm.ResourcePath))
	})
	pair("azurearm.WriteError 400 InvalidParameter", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 LocationRequired", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 NicInUse", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonNicInUse, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 NotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 OperationNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonOperationNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 PropertyChangeNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonPropertyChangeNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("writeNotImplemented", func(w http.ResponseWriter, r *http.Request) { writeNotImplemented(w, "what") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
