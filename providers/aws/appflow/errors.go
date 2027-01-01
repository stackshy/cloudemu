package appflow

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

// notFound builds a ResourceNotFoundException-tagged error.
func notFound(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExResourceNotFound, format, args...)
}

// conflict builds a ConflictException-tagged error for a duplicate resource.
func conflict(format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExConflict, format, args...)
}

// unsupported builds an UnsupportedOperationException-tagged error.
func unsupported(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExUnsupportedOp, format, args...)
}

// validation builds a ValidationException-tagged error for invalid input.
func validation(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExValidation, format, args...)
}

// connectorFailure builds a ConnectorServerException-tagged error: the connector
// endpoint could not return the data.
func connectorFailure(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExConnectorServer, format, args...)
}
