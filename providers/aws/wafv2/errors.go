package wafv2

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

// nonexistent builds a WAFNonexistentItemException-tagged error.
func nonexistent(format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExNonexistentItem, format, args...)
}

// duplicate builds a WAFDuplicateItemException-tagged error.
func duplicate(format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExDuplicateItem, format, args...)
}

// staleLock builds a WAFOptimisticLockException-tagged error.
func staleLock(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExOptimisticLock, format, args...)
}

// invalidParameter builds a WAFInvalidParameterException-tagged error.
func invalidParameter(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExInvalidParameter, format, args...)
}

// associated builds a WAFAssociatedItemException-tagged error, returned when a
// resource is deleted while still associated with or referenced by another.
func associated(format string, args ...any) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExAssociatedItem, format, args...)
}

// limitsExceeded builds a WAFLimitsExceededException-tagged error, returned when
// rules need more WCU than the web ACL or rule group allows.
func limitsExceeded(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExLimitsExceeded, format, args...)
}
