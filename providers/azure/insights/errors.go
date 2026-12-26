package insights

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/insights/driver"
)

func badRequest(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonInvalidDefinition, format, args...)
}

func invalidPayload(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonInvalidDataFlow, format, args...)
}
