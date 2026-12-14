package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// Route 53 Resolver exception names that have no canonical error code of their
// own. A TypedError carries one so the wire layer can surface the exact AWS
// exception while the error still answers to its canonical code.
const (
	ExceptionResourceInUse = "ResourceInUseException"
	ExceptionConflict      = "ConflictException"
	ExceptionValidation    = "ValidationException"
)

// TypedError is a canonical error tagged with the AWS exception it maps to.
type TypedError struct {
	Exception string
	Err       *cerrors.Error
}

func (e *TypedError) Error() string { return e.Err.Error() }

// Unwrap exposes the canonical error so cerrors.GetCode keeps working.
func (e *TypedError) Unwrap() error { return e.Err }

// NewTypedError returns an error with the given canonical code and message that
// the wire layer reports as the named AWS exception.
func NewTypedError(exception string, code cerrors.Code, msg string) error {
	return &TypedError{Exception: exception, Err: cerrors.New(code, msg)}
}
