package ssm

import "github.com/stackshy/cloudemu/v2/errors"

// SSM exception names this package raises directly.
const (
	excDocumentAlreadyExists        = "DocumentAlreadyExists"
	excDocumentLimitExceeded        = "DocumentLimitExceeded"
	excDocumentVersionLimitExceeded = "DocumentVersionLimitExceeded"
	excDocumentPermissionLimit      = "DocumentPermissionLimit"
	excDuplicateDocumentContent     = "DuplicateDocumentContent"
	excDuplicateDocumentVersionName = "DuplicateDocumentVersionName"
	excInvalidDocument              = "InvalidDocument"
	excInvalidDocumentContent       = "InvalidDocumentContent"
	excInvalidDocumentOperation     = "InvalidDocumentOperation"
	excInvalidDocumentSchemaVersion = "InvalidDocumentSchemaVersion"
	excInvalidDocumentVersion       = "InvalidDocumentVersion"
	excInvalidFilterKey             = "InvalidFilterKey"
	excInvalidInstanceID            = "InvalidInstanceId"
	excInvalidCommandID             = "InvalidCommandId"
	excInvocationDoesNotExist       = "InvocationDoesNotExist"
	excInvalidPluginName            = "InvalidPluginName"
	excInvalidInstanceInfoFilter    = "InvalidInstanceInformationFilterValue"
	excInvalidPermissionType        = "InvalidPermissionType"
	excInvalidResourceID            = "InvalidResourceId"
	excInvalidResourceType          = "InvalidResourceType"
	excMaxDocumentSizeExceeded      = "MaxDocumentSizeExceeded"
	excValidation                   = "ValidationException"
)

// ssmErrf builds an error whose reason is the SSM exception name. Without one the
// handler answers every NotFound with ParameterNotFound, which only fits
// Parameter Store.
func ssmErrf(exception string, code errors.Code, format string, args ...any) error {
	return errors.NewReasonf(code, exception, format, args...)
}

// invalidDocumentErr is the InvalidDocument error for a name that does not
// resolve. Terraform matches on the exception name, and older provider
// versions also on this message.
func invalidDocumentErr(name string) error {
	return ssmErrf(excInvalidDocument, errors.NotFound, "Document with name %s does not exist.", name)
}

// awsOwnedErr rejects a change to a read-only AWS-owned document.
func awsOwnedErr(name string) error {
	return ssmErrf(excInvalidDocumentOperation, errors.FailedPrecondition,
		"Document %s is owned by Amazon and can't be modified or deleted.", name)
}
