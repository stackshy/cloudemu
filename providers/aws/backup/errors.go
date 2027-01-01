package backup

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// notFound builds a ResourceNotFoundException-tagged error.
func notFound(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExResourceNotFound, format, args...)
}

// alreadyExists builds an AlreadyExistsException-tagged error.
func alreadyExists(format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExAlreadyExists, format, args...)
}

// invalidParam builds an InvalidParameterValueException-tagged error.
func invalidParam(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExInvalidParameter, format, args...)
}

// missingParam builds a MissingParameterValueException-tagged error.
func missingParam(msg string) error {
	return errors.NewReason(errors.InvalidArgument, driver.ExMissingParameter, msg)
}

// invalidRequest builds an InvalidRequestException-tagged error, used for the
// state-machine guards (deleting a plan that still has selections, or a vault
// whose Vault Lock has become immutable).
func invalidRequest(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExInvalidRequest, format, args...)
}

// invalidState builds an InvalidResourceStateException-tagged error, used when a
// resource is in a state that does not allow the operation.
func invalidState(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExInvalidState, format, args...)
}
