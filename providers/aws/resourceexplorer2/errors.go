package resourceexplorer2

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

func notFound(format string, args ...any) error {
	return &driver.APIError{Exception: driver.ExNotFound, Err: errors.Newf(errors.NotFound, format, args...)}
}

func validation(format string, args ...any) error {
	return &driver.APIError{Exception: driver.ExValidation, Err: errors.Newf(errors.InvalidArgument, format, args...)}
}

func conflict(format string, args ...any) error {
	return &driver.APIError{Exception: driver.ExConflict, Err: errors.Newf(errors.AlreadyExists, format, args...)}
}

func unauthorized(format string, args ...any) error {
	return &driver.APIError{Exception: driver.ExUnauthorized, Err: errors.Newf(errors.PermissionDenied, format, args...)}
}

func accessDenied(format string, args ...any) error {
	return &driver.APIError{Exception: driver.ExAccessDenied, Err: errors.Newf(errors.PermissionDenied, format, args...)}
}
