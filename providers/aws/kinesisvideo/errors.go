package kinesisvideo

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kinesisvideo/driver"
)

// notFound builds a ResourceNotFoundException-tagged error.
func notFound(what, id string) error {
	return errors.NewReasonf(errors.NotFound, driver.ExResourceNotFound, "%s %s not found", what, id)
}

// inUse builds a ResourceInUseException-tagged error for a duplicate create.
func inUse(what, id string) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExResourceInUse, "%s %s already exists", what, id)
}

// invalid builds an InvalidArgumentException-tagged error for invalid input.
func invalid(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExInvalidArgument, format, args...)
}

// invalidResourceFormat builds an InvalidResourceFormatException-tagged error
// for a malformed ARN.
func invalidResourceFormat(arn string) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExInvalidResourceFormat, "invalid resource ARN format: %s", arn)
}

// versionMismatch builds a VersionMismatchException-tagged error for a
// CurrentVersion that is not the resource's latest version.
func versionMismatch(what, version string) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExVersionMismatch,
		"current version %s does not match %s version", version, what)
}

// tagLimitExceeded builds a TagsPerResourceExceededLimitException-tagged error.
func tagLimitExceeded(count int) error {
	return errors.NewReasonf(errors.ResourceExhausted, driver.ExTagsPerResourceExceeded,
		"a resource can have at most %d tags, got %d", maxTagsPerResource, count)
}
