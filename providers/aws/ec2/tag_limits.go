package ec2

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// The tag restrictions of EC2. Lengths count Unicode characters. Tags in the
// reserved namespace are AWS-generated and do not count toward the limit.
const (
	maxUserTagsPerResource = 50
	maxTagKeyLen           = 128
	maxTagValueLen         = 256
	reservedTagPrefix      = "aws:"
)

var _ driver.TagLimiter = (*Mock)(nil)

func errTagLimit() error {
	return cerrors.NewReason(cerrors.ResourceExhausted, "TagLimitExceeded", "The maximum number of tags per resource is 50")
}

// CheckUserTags implements driver.TagLimiter. A value may start with "aws:".
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckUserTags(_ context.Context, tags map[string]string) error {
	if len(tags) > maxUserTagsPerResource {
		return errTagLimit()
	}

	for k, v := range tags {
		if strings.HasPrefix(k, reservedTagPrefix) {
			return cerrors.NewReason(cerrors.InvalidArgument, "InvalidTagKey.Malformed",
				"The specified tag key is not valid. Tag keys cannot be empty or null, and cannot start with aws:")
		}

		if utf8.RuneCountInString(k) > maxTagKeyLen {
			return cerrors.New(cerrors.InvalidArgument, fmt.Sprintf("Tag key exceeds the maximum length of %d characters", maxTagKeyLen))
		}

		if utf8.RuneCountInString(v) > maxTagValueLen {
			return cerrors.New(cerrors.InvalidArgument, fmt.Sprintf("Tag value exceeds the maximum length of %d characters", maxTagValueLen))
		}
	}

	return nil
}

// CheckTagCount implements driver.TagLimiter. A key existing already has is
// overwritten, not added.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckTagCount(_ context.Context, existing, tags map[string]string) error {
	n := len(tags)

	for k := range existing {
		if _, overwritten := tags[k]; !overwritten && !strings.HasPrefix(k, reservedTagPrefix) {
			n++
		}
	}

	if n > maxUserTagsPerResource {
		return errTagLimit()
	}

	return nil
}
