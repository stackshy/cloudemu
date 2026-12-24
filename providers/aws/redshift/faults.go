package redshift

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// FaultError is an error that carries the exact AWS error code to report. It
// wraps a cloudemu error, so the portable checks (IsNotFound and the like)
// still work on it.
type FaultError struct {
	// AWSCode is the Redshift error code, such as "InvalidSubnet".
	AWSCode string
	err     *cerrors.Error
}

// Error implements the error interface.
func (e *FaultError) Error() string { return e.err.Error() }

// Unwrap returns the wrapped cloudemu error.
func (e *FaultError) Unwrap() error { return e.err }

func newFault(kind cerrors.Code, awsCode, format string, args ...any) error {
	return &FaultError{AWSCode: awsCode, err: cerrors.Newf(kind, format, args...)}
}

func errClusterNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "Redshift cluster %q not found", id)
}
