package apprunner

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apprunner/driver"
)

// notFound builds a ResourceNotFoundException-tagged error.
func notFound(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExResourceNotFound, format, args...)
}

// invalidRequest builds an InvalidRequestException-tagged error for invalid
// input.
func invalidRequest(msg string) error {
	return errors.NewReason(errors.InvalidArgument, driver.ExInvalidRequest, msg)
}

// invalidState builds an InvalidStateException-tagged error for an illegal state
// transition (for example pausing a service that is not running).
func invalidState(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExInvalidState, format, args...)
}
