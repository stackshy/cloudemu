package apimanagement

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/apimanagement/driver"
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

	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	reason("writeErr apimanagement.ErrLocationMismatch", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrLocationMismatch) })
	reason("writeErr apimanagement.ErrNameNotAvailable", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrNameNotAvailable) })
	reason("writeErr apimanagement.ErrSoftDeleted", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrSoftDeleted) })
	reason("writeErr apimanagement.ErrTierNotSupported", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrTierNotSupported) })
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 MethodNotAllowedInPricingTier", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonMethodNotAllowedInPricingTier, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 ValidationError", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonValidationError, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 InvalidResourceType", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 InvalidResourceLocation", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonInvalidResourceLocation, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 ServiceAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.AlreadyExists, azurearm.ReasonServiceAlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 ServiceAlreadyExistsInSoftDeletedState", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.AlreadyExists, azurearm.ReasonServiceAlreadyExistsInSoftDeletedState, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 412 PreconditionFailed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Aborted, servetest.ErrorGoldenMessage))
	})
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w) })
	pair("unsupportedChild", func(w http.ResponseWriter, r *http.Request) { unsupportedChild(w, "what") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
