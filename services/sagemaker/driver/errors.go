package driver

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// SageMaker exception names, as they appear in the X-Amzn-ErrorType header and
// __type member of an awsJson1_1 error. The sagemaker SDK models only
// ConflictException, ResourceInUse, ResourceLimitExceeded and ResourceNotFound;
// everything else (ValidationException included) surfaces as a generic API
// error carrying the same code.
const (
	ExValidation            = "ValidationException"
	ExResourceNotFound      = "ResourceNotFound"
	ExResourceInUse         = "ResourceInUse"
	ExResourceLimitExceeded = "ResourceLimitExceeded"
	ExConflict              = "ConflictException"
)

// Conflict returns a ConflictException (an update or delete that conflicts
// with the resource's current state or with another in-flight operation).
func Conflict(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.Aborted, ExConflict, format, args...)
}

// InUse returns a ResourceInUse error (deleting or changing a resource that
// other resources still depend on).
func InUse(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, ExResourceInUse, format, args...)
}

// LimitExceeded returns a ResourceLimitExceeded error (an account quota).
func LimitExceeded(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.ResourceExhausted, ExResourceLimitExceeded, format, args...)
}

// ExModelError is the runtime exception for a model container that answered an
// invocation with a non-2xx status (HTTP 424 on the wire).
const ExModelError = "ModelError"

// ModelErrorDetails are the details of a ModelError: the status the container
// answered the invocation with, which CloudWatch counts as a 4XX or a 5XX error.
type ModelErrorDetails struct {
	OriginalStatusCode int
}

// ModelFailure is the error of an invocation the model container answered with
// status and message.
func ModelFailure(status int, message string) error {
	return cerrors.NewReason(cerrors.FailedPrecondition, ExModelError, message).WithDetails(ModelErrorDetails{OriginalStatusCode: status})
}
