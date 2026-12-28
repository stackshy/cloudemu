package kafka

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kafka/driver"
)

// notFound builds a NotFoundException-tagged error.
func notFound(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExNotFound, format, args...)
}

// conflict builds a ConflictException-tagged error (duplicate resource).
func conflict(format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExConflict, format, args...)
}

// badRequest builds a BadRequestException-tagged error (invalid input).
func badRequest(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExBadRequest, format, args...)
}
