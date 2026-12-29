package opensearch

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// notFound builds a ResourceNotFoundException-tagged error.
func notFound(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExResourceNotFound, format, args...)
}

// alreadyExists builds a ResourceAlreadyExistsException-tagged error.
func alreadyExists(format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExResourceAlreadyExists, format, args...)
}

// validation builds a ValidationException-tagged error.
func validation(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExValidation, format, args...)
}

// dependencyFailure builds a DependencyFailureException-tagged error for a
// domain whose cluster is not available.
func dependencyFailure(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExDependencyFailure, format, args...)
}

// limitExceeded builds a LimitExceededException-tagged error for breaches of a
// documented maximum (e.g. the per-domain tag cap).
func limitExceeded(format string, args ...any) error {
	return errors.NewReasonf(errors.ResourceExhausted, driver.ExLimitExceeded, format, args...)
}

// invalidToken builds an InvalidPaginationTokenException-tagged error for a
// corrupt or out-of-range NextToken, so the client learns its token was bad
// instead of silently re-reading the first page.
func invalidToken(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExInvalidPaginationToken, format, args...)
}
