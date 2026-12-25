package appflow

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

// notFound builds a ResourceNotFoundException-tagged error.
func notFound(format string, args ...any) error {
	return &driver.APIError{
		Exception: driver.ExResourceNotFound,
		Err:       errors.Newf(errors.NotFound, format, args...),
	}
}

// conflict builds a ConflictException-tagged error for a duplicate resource.
func conflict(format string, args ...any) error {
	return &driver.APIError{
		Exception: driver.ExConflict,
		Err:       errors.Newf(errors.AlreadyExists, format, args...),
	}
}

// unsupported builds an UnsupportedOperationException-tagged error.
func unsupported(format string, args ...any) error {
	return &driver.APIError{
		Exception: driver.ExUnsupportedOp,
		Err:       errors.Newf(errors.InvalidArgument, format, args...),
	}
}

// validation builds a ValidationException-tagged error for invalid input.
func validation(format string, args ...any) error {
	return &driver.APIError{
		Exception: driver.ExValidation,
		Err:       errors.Newf(errors.InvalidArgument, format, args...),
	}
}

// connectorFailure builds a ConnectorServerException-tagged error: the connector
// endpoint could not return the data.
func connectorFailure(format string, args ...any) error {
	return &driver.APIError{
		Exception: driver.ExConnectorServer,
		Err:       errors.Newf(errors.InvalidArgument, format, args...),
	}
}
