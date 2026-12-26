package insights

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Reasons of the validation errors Azure Monitor answers differently from their
// code.
const (
	// ReasonInvalidProperty is a property value the resource type does not allow.
	ReasonInvalidProperty = "InvalidProperty"
	// ReasonMalformedProperties is a properties object the service cannot read.
	ReasonMalformedProperties = "MalformedProperties"
)

func badRequest(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, ReasonInvalidProperty, format, args...)
}

func invalidPayload(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, ReasonMalformedProperties, format, args...)
}
