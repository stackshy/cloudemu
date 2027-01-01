package mq

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/mq/driver"
)

// notFound builds a NotFoundException-tagged error for a resource identified by
// id or ARN.
func notFound(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExNotFound, format, args...)
}

// badRequest builds a BadRequestException-tagged error for invalid input.
func badRequest(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExBadRequest, format, args...)
}

// conflict builds a ConflictException-tagged error for a duplicate resource.
func conflict(format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExConflict, format, args...)
}
