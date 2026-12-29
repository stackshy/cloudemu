package driver

import (
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// OCIReadConditions are the if-match and if-none-match of GetObject and
// HeadObject. An empty one is absent.
type OCIReadConditions struct {
	IfMatch     string
	IfNoneMatch string
}

// Check compares the conditions with the ETag of the object. An if-match that
// fails is the error, an if-none-match that fails means the caller's copy is
// still current.
func (c OCIReadConditions) Check(etag string) (notModified bool, err error) {
	if c.IfMatch != "" && c.IfMatch != "*" && c.IfMatch != etag {
		return false, cerrors.NewReason(cerrors.FailedPrecondition, OCIReasonETagMismatch,
			"the if-match ETag "+strconv.Quote(c.IfMatch)+" does not match the current ETag")
	}

	return c.IfNoneMatch != "" && (c.IfNoneMatch == "*" || c.IfNoneMatch == etag), nil
}
