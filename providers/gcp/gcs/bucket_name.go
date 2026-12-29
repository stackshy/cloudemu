package gcs

import (
	"net"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	bucketNameMinLength      = 3
	bucketNameMaxLength      = 222
	bucketComponentMaxLength = 63
)

// bucketNamePattern is compiled once for bucket name validation.
var bucketNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*[a-z0-9]$`)

// validateBucketName enforces https://cloud.google.com/storage/docs/buckets#naming.
// Domain ownership and unspecified close misspellings are not modeled.
func validateBucketName(name string) error {
	if name == "" {
		return cerrors.New(cerrors.InvalidArgument, "bucket name required")
	}

	if len(name) < bucketNameMinLength || len(name) > bucketNameMaxLength || !bucketNamePattern.MatchString(name) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid bucket name: '%s'", name)
	}

	if strings.HasPrefix(name, "goog") || strings.Contains(name, "google") || strings.Contains(name, "g00gle") || net.ParseIP(name) != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid bucket name: '%s'", name)
	}

	for _, component := range strings.Split(name, ".") {
		if len(component) > bucketComponentMaxLength {
			return cerrors.Newf(cerrors.InvalidArgument, "Invalid bucket name: '%s'", name)
		}
	}

	return nil
}
