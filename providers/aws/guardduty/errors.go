package guardduty

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/guardduty/driver"
)

// notFound builds a ResourceNotFoundException-tagged error.
func notFound(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExResourceNotFound, format, args...)
}

// conflict builds a ConflictException-tagged error for a duplicate create.
func conflict(format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExConflict, format, args...)
}

// badRequest builds a BadRequestException-tagged error for invalid input. This
// is the exception real GuardDuty returns for malformed or missing arguments.
func badRequest(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExBadRequest, format, args...)
}
