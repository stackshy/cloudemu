package identity

import (
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// versionDateFormat is the layout of a policy's versionDate. OCI types the
// field as a calendar date (YYYY-MM-DD), not a timestamp, and its SDKs parse
// only that layout, so a full RFC 3339 time breaks every policy response.
const versionDateFormat = time.DateOnly

// validateVersionDate accepts an empty value, which leaves the policy with no
// version date, or a real calendar date in versionDateFormat. OCI documents no
// range for the date, so any well-formed one is taken, past or future.
func validateVersionDate(v string) error {
	if v == "" {
		return nil
	}

	if _, err := time.Parse(versionDateFormat, v); err != nil {
		return cerrors.Newf(cerrors.InvalidArgument,
			"versionDate %q is not a valid date in YYYY-MM-DD form", v)
	}

	return nil
}

// restoredVersionDate keeps a snapshot's versionDate only when it is a valid
// calendar date. Snapshots taken before versionDate became caller-set hold an
// RFC 3339 creation stamp the caller never chose, which is dropped.
func restoredVersionDate(v string) string {
	if validateVersionDate(v) != nil {
		return ""
	}

	return v
}
