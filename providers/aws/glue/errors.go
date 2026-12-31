package glue

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/glue/driver"
)

// entityNotFound builds an EntityNotFoundException-tagged error.
func entityNotFound(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExEntityNotFound, format, args...)
}

// schemaVersionNotFound builds a SchemaVersionNotFoundException-tagged error,
// used when a schema exists but the requested version does not.
func schemaVersionNotFound(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExSchemaVersionParseNotFound, format, args...)
}

// alreadyExists builds an AlreadyExistsException-tagged error.
func alreadyExists(format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExAlreadyExists, format, args...)
}

// invalidInput builds an InvalidInputException-tagged error.
func invalidInput(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExInvalidInput, format, args...)
}

// concurrentModification builds a ConcurrentModificationException-tagged error.
func concurrentModification(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExConcurrentModification, format, args...)
}

// resourceNumberLimit builds a ResourceNumberLimitExceededException-tagged error.
func resourceNumberLimit(format string, args ...any) error {
	return errors.NewReasonf(errors.ResourceExhausted, driver.ExResourceNumberLimit, format, args...)
}

// crawlerNotRunning builds a CrawlerNotRunningException-tagged error.
func crawlerNotRunning(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExCrawlerNotRunning, format, args...)
}

// conditionCheckFailure builds a ConditionCheckFailureException-tagged error,
// used when a conditional PutResourcePolicy precondition is not met.
func conditionCheckFailure(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExConditionCheckFailure, format, args...)
}

// versionMismatch builds a VersionMismatchException-tagged error, used when a
// PutResourcePolicy PolicyHashCondition does not match the stored policy hash.
func versionMismatch(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExVersionMismatch, format, args...)
}
