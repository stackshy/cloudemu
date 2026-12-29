// Package ec2tags holds the tag restrictions of EC2, which are the same for the
// resources of the ec2 and the vpc provider.
package ec2tags

import (
	"strings"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/errors"
)

// The limits of EC2. Lengths count Unicode characters.
const (
	MaxPerResource = 50
	maxKeyLen      = 128
	maxValueLen    = 256
)

// ReservedPrefix starts the key of an AWS-generated tag, which does not count
// toward the limit.
const ReservedPrefix = "aws:"

// refusal marks the errors of this package.
type refusal struct{}

// Refused reports whether err is a refusal of the tags and not of the resource.
func Refused(err error) bool {
	_, ok := errors.DetailOf[refusal](err)

	return ok
}

func errLimit() error {
	return errors.NewReason(errors.ResourceExhausted, "TagLimitExceeded",
		"The maximum number of tags per resource is 50").WithDetails(refusal{})
}

// Check checks the tags of one request. A value may start with "aws:".
func Check(tags map[string]string) error {
	if len(tags) > MaxPerResource {
		return errLimit()
	}

	for k, v := range tags {
		if strings.HasPrefix(k, ReservedPrefix) {
			return errors.NewReason(errors.InvalidArgument, "InvalidTagKey.Malformed",
				"The specified tag key is not valid. Tag keys cannot be empty or null, and cannot start with aws:").WithDetails(refusal{})
		}

		if utf8.RuneCountInString(k) > maxKeyLen {
			return errors.Newf(errors.InvalidArgument, "Tag key exceeds the maximum length of %d characters", maxKeyLen).WithDetails(refusal{})
		}

		if utf8.RuneCountInString(v) > maxValueLen {
			return errors.Newf(errors.InvalidArgument, "Tag value exceeds the maximum length of %d characters", maxValueLen).WithDetails(refusal{})
		}
	}

	return nil
}

// CheckCount refuses tags that would give a resource holding existing more tags
// than it may have. A key existing already has is overwritten, not added.
func CheckCount(existing, tags map[string]string) error {
	n := len(tags)

	for k := range existing {
		if _, overwritten := tags[k]; !overwritten && !strings.HasPrefix(k, ReservedPrefix) {
			n++
		}
	}

	if n > MaxPerResource {
		return errLimit()
	}

	return nil
}
