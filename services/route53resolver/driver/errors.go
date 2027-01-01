package driver

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Route 53 Resolver exception names that have no canonical error code of their
// own. An error carries one as its reason so the wire layer can surface the exact AWS
// exception while the error still answers to its canonical code.
const (
	ExceptionResourceInUse = "ResourceInUseException"
	ExceptionConflict      = "ConflictException"
	ExceptionValidation    = "ValidationException"
)

// NewTypedError returns an error with the given canonical code and message that
// the wire layer reports as the named AWS exception.
func NewTypedError(exception string, code cerrors.Code, msg string) error {
	return cerrors.NewReason(code, exception, msg)
}
