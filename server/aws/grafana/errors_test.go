package grafana

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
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
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=\"api key\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "api key"}))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=\"service account token\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "service account token"}))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=\"service account\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "service account"}))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=workspace}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "workspace"}))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException ResourceType=\"api key\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "api key"}))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException ResourceType=\"service account token\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "service account token"}))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException ResourceType=\"service account\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "service account"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=authenticationProviders}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "authenticationProviders"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=configuration}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "configuration"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=grafanaVersion}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "grafanaVersion"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=id}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "id"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=licenseType}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "licenseType"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=resourceArn}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "resourceArn"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=samlConfiguration}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "samlConfiguration"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=samlConfiguration.idpMetadata}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "samlConfiguration.idpMetadata"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=samlConfiguration.idpMetadata.url}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "samlConfiguration.idpMetadata.url"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=samlConfiguration.loginValidityDuration}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "samlConfiguration.loginValidityDuration"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=secondsToLive}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "secondsToLive"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=tags}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "tags"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=updateInstructionBatch}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "updateInstructionBatch"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=users}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "users"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=workspaceId}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "workspaceId"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Field=workspaceName}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{Field: "workspaceName"}))
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=ConflictException ResourceType=workspace}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "workspace"}))
	})
	reason("writeErr APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException ResourceType=\"api key\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "api key"}))
	})
	reason("writeErr APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException ResourceType=\"service account token\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "service account token"}))
	})
	reason("writeErr APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException ResourceType=\"service account\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetail{ResourceType: "service account"}))
	})
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w) })
	pair("notFoundPath", func(w http.ResponseWriter, r *http.Request) { notFoundPath(w, "path") })
	pair("writeError 404 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeError 405 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("writeErrorBody 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeValidation(w, new(errorBody))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
