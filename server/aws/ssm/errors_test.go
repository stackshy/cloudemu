package ssm

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/services/parameterstore/driver"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// errorsGoldenSSMException stands in for the provider errors that answer
// SSMException, which the test cannot build.
type errorsGoldenSSMException struct {
	code cerrors.Code
	r0   string
	r1   int
}

func (e *errorsGoldenSSMException) Error() string {
	return cerrors.New(e.code, servetest.ErrorGoldenMessage).Error()
}

func (e *errorsGoldenSSMException) Unwrap() error {
	return cerrors.New(e.code, servetest.ErrorGoldenMessage)
}

func (e *errorsGoldenSSMException) SSMException() (string, int) { return e.r0, e.r1 }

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
	codes("writeSettingErr", func(w http.ResponseWriter, r *http.Request, err error) { writeSettingErr(w, err) })
	codes("writeTagErr", func(w http.ResponseWriter, r *http.Request, err error) { writeTagErr(w, err) })
	reason("writeErr apiError{code=NotFound exception=InvalidCommandId}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidCommandId", r1: 400})
	})
	reason("writeErr apiError{code=NotFound exception=InvalidDocument}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidDocument", r1: 400})
	})
	reason("writeErr apiError{code=NotFound exception=InvalidDocumentVersion}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidDocumentVersion", r1: 400})
	})
	reason("writeErr apiError{code=NotFound exception=InvalidInstanceId}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidInstanceId", r1: 400})
	})
	reason("writeErr apiError{code=NotFound exception=InvocationDoesNotExist}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvocationDoesNotExist", r1: 400})
	})
	reason("writeErr apiError{code=AlreadyExists exception=DocumentAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.AlreadyExists, r0: "DocumentAlreadyExists", r1: 400})
	})
	reason("writeErr apiError{code=AlreadyExists exception=DuplicateDocumentContent}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.AlreadyExists, r0: "DuplicateDocumentContent", r1: 400})
	})
	reason("writeErr apiError{code=AlreadyExists exception=DuplicateDocumentVersionName}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.AlreadyExists, r0: "DuplicateDocumentVersionName", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidDocument}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocument", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidDocumentContent}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocumentContent", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidDocumentSchemaVersion}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocumentSchemaVersion", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidDocumentVersion}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocumentVersion", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidFilterKey}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidFilterKey", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidInstanceInformationFilterValue}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidInstanceInformationFilterValue", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidParameters}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidParameters", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidPermissionType}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidPermissionType", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidPluginName}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidPluginName", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=MaxDocumentSizeExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "MaxDocumentSizeExceeded", r1: 400})
	})
	reason("writeErr apiError{code=InvalidArgument exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "ValidationException", r1: 400})
	})
	reason("writeErr apiError{code=FailedPrecondition exception=InvalidDocumentOperation}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.FailedPrecondition, r0: "InvalidDocumentOperation", r1: 400})
	})
	reason("writeErr apiError{code=FailedPrecondition exception=InvalidInstanceId}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.FailedPrecondition, r0: "InvalidInstanceId", r1: 400})
	})
	reason("writeErr apiError{code=ResourceExhausted exception=DocumentLimitExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.ResourceExhausted, r0: "DocumentLimitExceeded", r1: 400})
	})
	reason("writeErr apiError{code=ResourceExhausted exception=DocumentPermissionLimit}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.ResourceExhausted, r0: "DocumentPermissionLimit", r1: 400})
	})
	reason("writeErr apiError{code=ResourceExhausted exception=DocumentVersionLimitExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenSSMException{code: cerrors.ResourceExhausted, r0: "DocumentVersionLimitExceeded", r1: 400})
	})
	reason("writeSettingErr apiError{code=NotFound exception=InvalidCommandId}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidCommandId", r1: 400})
	})
	reason("writeSettingErr apiError{code=NotFound exception=InvalidDocument}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidDocument", r1: 400})
	})
	reason("writeSettingErr apiError{code=NotFound exception=InvalidDocumentVersion}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidDocumentVersion", r1: 400})
	})
	reason("writeSettingErr apiError{code=NotFound exception=InvalidInstanceId}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidInstanceId", r1: 400})
	})
	reason("writeSettingErr apiError{code=NotFound exception=InvocationDoesNotExist}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvocationDoesNotExist", r1: 400})
	})
	reason("writeSettingErr apiError{code=AlreadyExists exception=DocumentAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.AlreadyExists, r0: "DocumentAlreadyExists", r1: 400})
	})
	reason("writeSettingErr apiError{code=AlreadyExists exception=DuplicateDocumentContent}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.AlreadyExists, r0: "DuplicateDocumentContent", r1: 400})
	})
	reason("writeSettingErr apiError{code=AlreadyExists exception=DuplicateDocumentVersionName}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.AlreadyExists, r0: "DuplicateDocumentVersionName", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=InvalidDocument}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocument", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=InvalidDocumentContent}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocumentContent", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=InvalidDocumentSchemaVersion}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocumentSchemaVersion", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=InvalidDocumentVersion}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocumentVersion", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=InvalidFilterKey}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidFilterKey", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=InvalidInstanceInformationFilterValue}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidInstanceInformationFilterValue", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=InvalidParameters}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidParameters", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=InvalidPermissionType}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidPermissionType", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=InvalidPluginName}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidPluginName", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=MaxDocumentSizeExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "MaxDocumentSizeExceeded", r1: 400})
	})
	reason("writeSettingErr apiError{code=InvalidArgument exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "ValidationException", r1: 400})
	})
	reason("writeSettingErr apiError{code=FailedPrecondition exception=InvalidDocumentOperation}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.FailedPrecondition, r0: "InvalidDocumentOperation", r1: 400})
	})
	reason("writeSettingErr apiError{code=FailedPrecondition exception=InvalidInstanceId}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.FailedPrecondition, r0: "InvalidInstanceId", r1: 400})
	})
	reason("writeSettingErr apiError{code=ResourceExhausted exception=DocumentLimitExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.ResourceExhausted, r0: "DocumentLimitExceeded", r1: 400})
	})
	reason("writeSettingErr apiError{code=ResourceExhausted exception=DocumentPermissionLimit}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.ResourceExhausted, r0: "DocumentPermissionLimit", r1: 400})
	})
	reason("writeSettingErr apiError{code=ResourceExhausted exception=DocumentVersionLimitExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeSettingErr(w, &errorsGoldenSSMException{code: cerrors.ResourceExhausted, r0: "DocumentVersionLimitExceeded", r1: 400})
	})
	reason("writeSettingErr driver.ErrServiceSettingNotFound", func(w http.ResponseWriter, r *http.Request) { writeSettingErr(w, driver.ErrServiceSettingNotFound) })
	reason("writeTagErr apiError{code=NotFound exception=InvalidCommandId}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidCommandId", r1: 400})
	})
	reason("writeTagErr apiError{code=NotFound exception=InvalidDocument}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidDocument", r1: 400})
	})
	reason("writeTagErr apiError{code=NotFound exception=InvalidDocumentVersion}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidDocumentVersion", r1: 400})
	})
	reason("writeTagErr apiError{code=NotFound exception=InvalidInstanceId}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvalidInstanceId", r1: 400})
	})
	reason("writeTagErr apiError{code=NotFound exception=InvocationDoesNotExist}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.NotFound, r0: "InvocationDoesNotExist", r1: 400})
	})
	reason("writeTagErr apiError{code=AlreadyExists exception=DocumentAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.AlreadyExists, r0: "DocumentAlreadyExists", r1: 400})
	})
	reason("writeTagErr apiError{code=AlreadyExists exception=DuplicateDocumentContent}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.AlreadyExists, r0: "DuplicateDocumentContent", r1: 400})
	})
	reason("writeTagErr apiError{code=AlreadyExists exception=DuplicateDocumentVersionName}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.AlreadyExists, r0: "DuplicateDocumentVersionName", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=InvalidDocument}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocument", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=InvalidDocumentContent}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocumentContent", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=InvalidDocumentSchemaVersion}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocumentSchemaVersion", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=InvalidDocumentVersion}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidDocumentVersion", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=InvalidFilterKey}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidFilterKey", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=InvalidInstanceInformationFilterValue}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidInstanceInformationFilterValue", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=InvalidParameters}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidParameters", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=InvalidPermissionType}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidPermissionType", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=InvalidPluginName}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "InvalidPluginName", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=MaxDocumentSizeExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "MaxDocumentSizeExceeded", r1: 400})
	})
	reason("writeTagErr apiError{code=InvalidArgument exception=ValidationException}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.InvalidArgument, r0: "ValidationException", r1: 400})
	})
	reason("writeTagErr apiError{code=FailedPrecondition exception=InvalidDocumentOperation}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.FailedPrecondition, r0: "InvalidDocumentOperation", r1: 400})
	})
	reason("writeTagErr apiError{code=FailedPrecondition exception=InvalidInstanceId}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.FailedPrecondition, r0: "InvalidInstanceId", r1: 400})
	})
	reason("writeTagErr apiError{code=ResourceExhausted exception=DocumentLimitExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.ResourceExhausted, r0: "DocumentLimitExceeded", r1: 400})
	})
	reason("writeTagErr apiError{code=ResourceExhausted exception=DocumentPermissionLimit}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.ResourceExhausted, r0: "DocumentPermissionLimit", r1: 400})
	})
	reason("writeTagErr apiError{code=ResourceExhausted exception=DocumentVersionLimitExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeTagErr(w, &errorsGoldenSSMException{code: cerrors.ResourceExhausted, r0: "DocumentVersionLimitExceeded", r1: 400})
	})
	pair("awsjson.WriteError 400 HierarchyLevelLimitExceededException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "HierarchyLevelLimitExceededException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 HierarchyTypeMismatchException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "HierarchyTypeMismatchException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidFilterKey", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidFilterKey", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidFilterOption", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidFilterOption", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidKeyId", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidKeyId", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidNextToken", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidNextToken", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidResourceId", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidResourceId", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidResourceType", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidResourceType", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ParameterAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ParameterLimitExceeded", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.ResourceExhausted, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ParameterNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ParameterVersionNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ParameterVersionNotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ServiceSettingNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ServiceSettingNotFound", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnsupportedOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, "UnsupportedOperationException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnsupportedParameterType", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, "UnsupportedParameterType", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 500 InternalServerError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
