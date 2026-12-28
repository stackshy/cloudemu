package ssm

import (
	stderrors "errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// Exceptions that answer more than one error.
const (
	excIncompatiblePolicy     = "IncompatiblePolicyException"
	excInvalidPolicyAttribute = "InvalidPolicyAttributeException"
	excInvalidPolicyType      = "InvalidPolicyTypeException"
	excPoliciesLimitExceeded  = "PoliciesLimitExceededException"
	excValidation             = "ValidationException"
)

// errorTable holds the SSM exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: "ParameterNotFound"},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "ParameterAlreadyExists"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: excValidation},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServerError"},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "ParameterLimitExceeded"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "TooManyUpdates"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			"DocumentAlreadyExists",
			"DocumentLimitExceeded",
			"DocumentPermissionLimit",
			"DocumentVersionLimitExceeded",
			"DuplicateDocumentContent",
			"DuplicateDocumentVersionName",
			"HierarchyLevelLimitExceededException",
			"HierarchyTypeMismatchException",
			excIncompatiblePolicy,
			"InvalidCommandId",
			"InvalidDocument",
			"InvalidDocumentContent",
			"InvalidDocumentOperation",
			"InvalidDocumentSchemaVersion",
			"InvalidDocumentVersion",
			"InvalidFilterKey",
			"InvalidFilterOption",
			"InvalidInstanceId",
			"InvalidInstanceInformationFilterValue",
			"InvalidKeyId",
			"InvalidNextToken",
			"InvalidParameters",
			"InvalidPermissionType",
			"InvalidPluginName",
			excInvalidPolicyAttribute,
			excInvalidPolicyType,
			"InvalidResourceId",
			"InvalidResourceType",
			"InvocationDoesNotExist",
			"MaxDocumentSizeExceeded",
			"ParameterVersionNotFound",
			excPoliciesLimitExceeded,
			"ServiceSettingNotFound",
			"UnsupportedOperationException",
			"UnsupportedParameterType",
			excValidation,
		},
	})})
}

// writeErr maps canonical cloudemu errors to SSM JSON error responses. SSM
// returns errors as HTTP 400 with a "__type" body the SDK maps to a typed
// exception.
func writeErr(w http.ResponseWriter, err error) {
	// A provider error may name its exact SSM exception (InvalidDocument,
	// InvalidInstanceId, ...). The code mapping below only fits Parameter Store.
	var ex interface {
		SSMException() (string, int)
	}

	if stderrors.As(err, &ex) {
		name, _ := ex.SSMException()
		err = wire.WithReason(err, name)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
