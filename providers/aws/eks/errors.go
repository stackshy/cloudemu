package eks

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// invalidStateErrf builds an InvalidStateException (HTTP 400). EKS returns it
// when a readiness check blocks a version change. force overrides it.
func invalidStateErrf(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, "InvalidStateException", format, args...)
}

// resourceInUseErrf builds a ResourceInUseException (HTTP 409) carrying a
// FailedPrecondition canonical code.
func resourceInUseErrf(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, "ResourceInUseException", format, args...)
}
