package insights

import (
	"errors"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// ARM error codes Azure Monitor answers with.
const (
	CodeBadRequest     = "BadRequest"
	CodeInvalidPayload = "InvalidPayload"
)

// CodedError is a validation error that carries the ARM error code Azure
// returns for it. It unwraps to a cerrors InvalidArgument, so callers that only
// know the canonical codes still see a 400.
type CodedError struct {
	ARMCode string
	err     *cerrors.Error
}

func (e *CodedError) Error() string { return e.err.Error() }

// Unwrap exposes the canonical error.
func (e *CodedError) Unwrap() error { return e.err }

func badRequest(format string, args ...any) error {
	return &CodedError{ARMCode: CodeBadRequest, err: cerrors.New(cerrors.InvalidArgument, fmt.Sprintf(format, args...))}
}

func invalidPayload(format string, args ...any) error {
	return &CodedError{ARMCode: CodeInvalidPayload, err: cerrors.New(cerrors.InvalidArgument, fmt.Sprintf(format, args...))}
}

// ARMCode returns the ARM error code err carries, or "" when it carries none.
func ARMCode(err error) string {
	var ce *CodedError
	if errors.As(err, &ce) {
		return ce.ARMCode
	}

	return ""
}
