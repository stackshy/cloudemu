package sfn

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

func smNotFound(arn string) error {
	return errors.NewReasonf(errors.NotFound, driver.ExStateMachineDoesNotExist, "state machine %q does not exist", arn)
}

func invalidDefinition(msg string) error {
	return errors.NewReason(errors.InvalidArgument, driver.ExInvalidDefinition, msg)
}

func smAlreadyExists(name string) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExStateMachineAlreadyExists, "state machine %q already exists", name)
}

func execNotFound(arn string) error {
	return errors.NewReasonf(errors.NotFound, driver.ExExecutionDoesNotExist, "execution %q does not exist", arn)
}

func execAlreadyExists(name string) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExExecutionAlreadyExists, "execution %q already exists", name)
}

// execNotRedrivable is the ExecutionNotRedrivable error RedriveExecution
// returns for an execution that cannot be redriven.
func execNotRedrivable(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExExecutionNotRedrivable, format, args...)
}

func activityNotFound(arn string) error {
	return errors.NewReasonf(errors.NotFound, driver.ExActivityDoesNotExist, "activity %q does not exist", arn)
}

func activityAlreadyExists(name string) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExActivityAlreadyExists, "activity %q already exists", name)
}

func mapRunNotFound(arn string) error {
	return errors.NewReasonf(errors.NotFound, driver.ExResourceNotFound, "map run %q does not exist", arn)
}

func resourceNotFound(arn string) error {
	return errors.NewReasonf(errors.NotFound, driver.ExResourceNotFound, "resource %q not found", arn)
}

// invalidArn builds an InvalidArn-tagged error.
func invalidArn(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExInvalidArn, format, args...)
}

// invalidName builds an InvalidName-tagged error.
func invalidName(msg string) error {
	return errors.NewReason(errors.InvalidArgument, driver.ExInvalidName, msg)
}

// missingRequiredParameter builds a MissingRequiredParameter-tagged error,
// returned when UpdateStateMachine supplies none of its updatable fields.
func missingRequiredParameter(msg string) error {
	return errors.NewReason(errors.InvalidArgument, driver.ExMissingRequiredParameter, msg)
}

// invalidExecutionInput builds an InvalidExecutionInput-tagged error, returned
// when a StartExecution Input is not valid JSON.
func invalidExecutionInput(msg string) error {
	return errors.NewReason(errors.InvalidArgument, driver.ExInvalidExecutionInput, msg)
}

// smTypeNotSupported builds the StateMachineTypeNotSupported error an
// operation returns for a state machine type it does not support.
func smTypeNotSupported(msg string) error {
	return errors.NewReason(errors.FailedPrecondition, driver.ExStateMachineTypeNotSupported, msg)
}

// invalidToken builds an InvalidToken-tagged error.
func invalidToken(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExInvalidToken, format, args...)
}

// tooManyTags builds a TooManyTags-tagged error.
func tooManyTags(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExTooManyTags, format, args...)
}

// conflict builds a ConflictException-tagged error.
func conflict(format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExConflict, format, args...)
}

// validationErr builds a ValidationException-tagged error.
func validationErr(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExValidation, format, args...)
}

// taskTimedOut builds a TaskTimedOut-tagged error: the token's task already
// closed (answered, timed out or its execution stopped).
func taskTimedOut(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExTaskTimedOut, format, args...)
}

// taskDoesNotExist builds a TaskDoesNotExist-tagged error.
func taskDoesNotExist(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExTaskDoesNotExist, format, args...)
}

// invalidOutput builds an InvalidOutput-tagged error.
func invalidOutput(msg string) error {
	return errors.NewReason(errors.InvalidArgument, driver.ExInvalidOutput, msg)
}
