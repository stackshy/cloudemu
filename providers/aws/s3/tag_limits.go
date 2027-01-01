package s3

import (
	"context"
	"strings"
	"unicode/utf16"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// S3 tag limits. Object tag sets hold at most 10 tags; keys are at most 128
// and values at most 256 Unicode characters, counted in UTF-16 code units as
// S3 stores tags internally. Keys starting with aws: are reserved for system
// tags.
const (
	maxObjectTags     = 10
	maxTagKeyLength   = 128
	maxTagValueLength = 256
	reservedTagPrefix = "aws:"
)

var (
	_ driver.ObjectTagValidator = (*Mock)(nil)
	_ driver.BucketCreator      = (*Mock)(nil)
)

// ValidateObjectTags implements driver.ObjectTagValidator: it applies the S3
// object tag rules to tags and reports the first violation. A nil or empty set is valid.
//
//cloudemu:nointercept a check that belongs to the intercepted write after it; no AWS operation
func (*Mock) ValidateObjectTags(tags map[string]string) error {
	return validateObjectTags(tags)
}

// validateObjectTags checks an object tag set: more than 10 tags is
// TooManyTags; an aws: key prefix or an over-long key or value is InvalidTag.
func validateObjectTags(tags map[string]string) error {
	if len(tags) > maxObjectTags {
		return cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonTooManyTags, "Object tags cannot be greater than 10")
	}

	for k, v := range tags {
		if strings.HasPrefix(k, reservedTagPrefix) {
			return cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonInvalidTag, "Your TagKey cannot be prefixed with aws:")
		}

		if err := checkTagLengths(k, v); err != nil {
			return err
		}
	}

	return nil
}

// Messages S3 uses for an aws:-prefixed bucket tag key, per operation:
// CreateBucket configuration tags get the longer wording, PutBucketTagging
// the system-tags one.
const (
	createBucketReservedTagMessage = `User-defined tag keys can't start with "aws:". ` +
		`This prefix is reserved for system tags. Remove "aws:" from your tag keys and try again.`
	putBucketTaggingReservedTagMessage = "System tags cannot be added/updated by requester"
)

// validateBucketTags checks a bucket tag set (CreateBucket configuration
// or PutBucketTagging): no aws: key prefix and the key/value length limits.
// reservedTagMessage is the operation's wording for an aws: key.
func validateBucketTags(tags map[string]string, reservedTagMessage string) error {
	for k, v := range tags {
		if strings.HasPrefix(k, reservedTagPrefix) {
			return cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonInvalidTag, reservedTagMessage)
		}

		if err := checkTagLengths(k, v); err != nil {
			return err
		}
	}

	return nil
}

// checkTagLengths enforces the 128 (key) / 256 (value) UTF-16 length limits.
func checkTagLengths(k, v string) error {
	if utf16Len(k) > maxTagKeyLength {
		return cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonInvalidTag,
			"The TagKey you have provided is too long, max 128")
	}

	if utf16Len(v) > maxTagValueLength {
		return cerrors.NewReason(cerrors.InvalidArgument, driver.S3ReasonInvalidTag,
			"The TagValue you have provided is too long, max 256")
	}

	return nil
}

// utf16Len is the length of s in UTF-16 code units.
func utf16Len(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// CreateBucketWithOptions implements driver.BucketCreator, the CreateBucket API:
// it refuses a name outside the bucket naming rules, which CreateBucket of the
// Go API does not. It validates the CreateBucketConfiguration tag set, creates
// the bucket in opts.Region, and stores the tags, so an invalid tag set never
// leaves a bucket behind.
func (m *Mock) CreateBucketWithOptions(ctx context.Context, name string, opts driver.CreateBucketOptions) error {
	if err := checkBucketName(name); err != nil {
		return err
	}

	if err := m.checkLocationConstraint(ctx, bucketRegion(opts.Region)); err != nil {
		return err
	}

	if err := validateBucketTags(opts.Tags, createBucketReservedTagMessage); err != nil {
		return err
	}

	if err := m.CreateBucketInRegion(ctx, name, opts.Region); err != nil {
		return err
	}

	if len(opts.Tags) == 0 {
		return nil
	}

	return m.PutBucketTagging(ctx, name, opts.Tags)
}

// checkBucketName refuses a name the CreateBucket API does not accept.
func checkBucketName(name string) error {
	if !driver.ValidS3BucketName(name) {
		return cerrors.NewReason(cerrors.InvalidArgument, "InvalidBucketName", "The specified bucket is not valid.")
	}

	return nil
}
