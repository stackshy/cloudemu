package codeartifact

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/services/codeartifact/driver"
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
	codes("writeErrNoNotFound", func(w http.ResponseWriter, r *http.Request, err error) { writeErrNoNotFound(w, err) })
	codes("writeUploadError", func(w http.ResponseWriter, r *http.Request, err error) { writeUploadError(w, err) })
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=\"\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: ""}))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=asset}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "asset"}))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=domain}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "domain"}))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=package}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "package"}))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=package-version}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "package-version"}))
	})
	reason("writeErr APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=repository}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "repository"}))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException ResourceType=\"\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: ""}))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException ResourceType=asset}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "asset"}))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException ResourceType=domain}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "domain"}))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException ResourceType=package}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "package"}))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException ResourceType=package-version}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "package-version"}))
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=ConflictException ResourceType=repository}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "repository"}))
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ValidationException Reason=FIELD_VALIDATION_FAILED}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{Reason: "FIELD_VALIDATION_FAILED"}))
	})
	reason("writeErr APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException ResourceType=asset}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "asset"}))
	})
	reason("writeErr APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException ResourceType=domain}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "domain"}))
	})
	reason("writeErr APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException ResourceType=repository}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "repository"}))
	})
	reason("writeErrNoNotFound APIError{Err=NotFound Exception=ResourceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErrNoNotFound APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=\"\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: ""}))
	})
	reason("writeErrNoNotFound APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=asset}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "asset"}))
	})
	reason("writeErrNoNotFound APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=domain}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "domain"}))
	})
	reason("writeErrNoNotFound APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=package}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "package"}))
	})
	reason("writeErrNoNotFound APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=package-version}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "package-version"}))
	})
	reason("writeErrNoNotFound APIError{Err=NotFound Exception=ResourceNotFoundException ResourceType=repository}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.NotFound, "ResourceNotFoundException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "repository"}))
	})
	reason("writeErrNoNotFound APIError{Err=AlreadyExists Exception=ConflictException}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage))
	})
	reason("writeErrNoNotFound APIError{Err=AlreadyExists Exception=ConflictException ResourceType=\"\"}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: ""}))
	})
	reason("writeErrNoNotFound APIError{Err=AlreadyExists Exception=ConflictException ResourceType=asset}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "asset"}))
	})
	reason("writeErrNoNotFound APIError{Err=AlreadyExists Exception=ConflictException ResourceType=domain}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "domain"}))
	})
	reason("writeErrNoNotFound APIError{Err=AlreadyExists Exception=ConflictException ResourceType=package}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "package"}))
	})
	reason("writeErrNoNotFound APIError{Err=AlreadyExists Exception=ConflictException ResourceType=package-version}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "package-version"}))
	})
	reason("writeErrNoNotFound APIError{Err=AlreadyExists Exception=ConflictException ResourceType=repository}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.AlreadyExists, "ConflictException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "repository"}))
	})
	reason("writeErrNoNotFound APIError{Err=InvalidArgument Exception=ValidationException Reason=FIELD_VALIDATION_FAILED}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{Reason: "FIELD_VALIDATION_FAILED"}))
	})
	reason("writeErrNoNotFound APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage))
	})
	reason("writeErrNoNotFound APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException ResourceType=asset}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "asset"}))
	})
	reason("writeErrNoNotFound APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException ResourceType=domain}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "domain"}))
	})
	reason("writeErrNoNotFound APIError{Err=ResourceExhausted Exception=ServiceQuotaExceededException ResourceType=repository}", func(w http.ResponseWriter, r *http.Request) {
		writeErrNoNotFound(w, cerrors.NewReason(cerrors.ResourceExhausted, "ServiceQuotaExceededException", servetest.ErrorGoldenMessage).WithDetails(driver.ResourceDetail{ResourceType: "repository"}))
	})
	reason("writeUploadError MaxBytesError{}", func(w http.ResponseWriter, r *http.Request) { writeUploadError(w, &http.MaxBytesError{}) })
	pair("notFoundPath", func(w http.ResponseWriter, r *http.Request) { notFoundPath(w, "path") })
	pair("writeError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, errorTable().Reasons["ValidationException"], errorBody{})
	})
	pair("writeError 402 ServiceQuotaExceededException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, errorTable().Reasons["ServiceQuotaExceededException"], errorBody{})
	})
	pair("writeError 403 AccessDeniedException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, errorTable().Reasons["AccessDeniedException"], errorBody{})
	})
	pair("writeError 404 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, errorTable().Reasons["ResourceNotFoundException"], errorBody{})
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
