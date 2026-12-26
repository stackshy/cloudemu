package objectstorage

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func serviceErrorf(code string, portable cerrors.Code, format string, args ...any) error {
	return &driver.OCIServiceError{Code: code, Err: cerrors.Newf(portable, format, args...)}
}

// bucketNotFound is OCI's answer for a bucket that does not exist or that the
// caller may not read: the two are not told apart.
func bucketNotFound(namespace, bucket string) error {
	return serviceErrorf(driver.OCICodeBucketNotFound, cerrors.NotFound,
		"Either the bucket named '%s' does not exist in the namespace '%s' or you are not authorized to access it",
		bucket, namespace)
}

// objectNotFound is OCI's answer for a missing object in a bucket.
func objectNotFound(bucket, object string) error {
	return serviceErrorf(driver.OCICodeObjectNotFound, cerrors.NotFound, "The object '%s' was not found in the bucket '%s'", object, bucket)
}

// checkETag applies if-match and if-none-match to a write against the current
// ETag, empty when nothing exists yet. if-none-match accepts only "*", as OCI's
// writes do.
func checkETag(current, ifMatch, ifNoneMatch string) error {
	if ifMatch != "" && (current == "" || (ifMatch != "*" && ifMatch != current)) {
		return serviceErrorf(driver.OCICodeIfMatchFailed, cerrors.FailedPrecondition,
			"the if-match ETag %q does not match the current ETag", ifMatch)
	}

	switch ifNoneMatch {
	case "":
	case "*":
		if current != "" {
			return serviceErrorf(driver.OCICodeIfNoneMatchFailed, cerrors.FailedPrecondition,
				"if-none-match is * but the resource already exists")
		}
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "if-none-match supports only *, got %q", ifNoneMatch)
	}

	return nil
}
