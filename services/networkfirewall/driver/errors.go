package driver

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Network Firewall exception names, as they appear in the "__type" member of an
// AWS JSON 1.0 error. The wire handler renders these verbatim, so the SDK
// surfaces the exact typed exception a real firewall returns.
const (
	ExInvalidOperation      = "InvalidOperationException"
	ExInvalidToken          = "InvalidTokenException"
	ExInvalidResourcePolicy = "InvalidResourcePolicyException"
	ExUnsupportedOperation  = "UnsupportedOperationException"
)

// InvalidOperation returns an InvalidOperationException: the request is valid
// but not allowed in the resource's current state (delete protection, a
// resource that is still in use, change protection).
func InvalidOperation(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, ExInvalidOperation, format, args...)
}

// InvalidToken returns an InvalidTokenException: the update token is stale.
func InvalidToken(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.Aborted, ExInvalidToken, format, args...)
}

// InvalidResourcePolicy returns an InvalidResourcePolicyException: a resource
// policy statement failed validation.
func InvalidResourcePolicy(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, ExInvalidResourcePolicy, format, args...)
}
