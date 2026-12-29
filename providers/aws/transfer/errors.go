package transfer

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

// notFound builds a ResourceNotFoundException-tagged error for a missing
// server, user, or SSH key.
func notFound(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExResourceNotFound, format, args...)
}

// alreadyExists builds a ResourceExistsException-tagged error for a duplicate
// create (server id collision or a user name already on the server).
func alreadyExists(format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExResourceExists, format, args...)
}

// invalidRequest builds an InvalidRequestException-tagged error for malformed
// or invalid input.
func invalidRequest(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExInvalidRequest, format, args...)
}
