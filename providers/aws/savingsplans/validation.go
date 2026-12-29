package savingsplans

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// CreateSavingsPlan commitment bounds. The API reference documents commitment as
// "a value between 0.001 and 1 million. You cannot specify more than five digits
// after the decimal point."
// https://docs.aws.amazon.com/savingsplans/latest/APIReference/API_CreateSavingsPlan.html
const (
	minCommitment     = 0.001
	maxCommitment     = 1_000_000
	maxTagKeyLength   = 128
	maxTagValueLength = 256
	reservedTagPrefix = "aws:"
)

// commitmentPattern is a plain decimal amount with at most five digits after
// the point. It is matched before parsing so the exponent, hex-float and signed
// forms strconv.ParseFloat also accepts ("1e2", "0x1p3", "+5") are rejected
// rather than stored verbatim.
var commitmentPattern = regexp.MustCompile(`^\d+(\.\d{1,5})?$`)

// validateCommitment enforces the documented CreateSavingsPlan commitment
// constraints: present, a plain decimal with at most five fractional digits,
// and within [0.001, 1000000]. Violations are ValidationException.
func validateCommitment(commitment string) error {
	if commitment == "" {
		return cerrors.New(cerrors.InvalidArgument, "commitment is required")
	}

	if !commitmentPattern.MatchString(commitment) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"commitment must be a decimal amount with at most 5 digits after the decimal point, got %s", commitment)
	}

	v, err := strconv.ParseFloat(commitment, 64)
	if err != nil || v < minCommitment || v > maxCommitment {
		return cerrors.Newf(cerrors.InvalidArgument,
			"commitment must be between 0.001 and 1000000, got %s", commitment)
	}

	return nil
}

// validateTags enforces the AWS-wide tag naming requirements: a tag key is 1-128
// Unicode characters and may not use the reserved aws: prefix (in any case),
// and a value is 0-256 characters.
// https://docs.aws.amazon.com/tag-editor/latest/userguide/best-practices-and-strats.html#tag-conventions
func validateTags(tags map[string]string) error {
	for k, v := range tags {
		if k == "" {
			return cerrors.New(cerrors.InvalidArgument, "tag key must not be empty")
		}

		if utf8.RuneCountInString(k) > maxTagKeyLength {
			return cerrors.Newf(cerrors.InvalidArgument,
				"tag key %q exceeds the maximum length of %d characters", k, maxTagKeyLength)
		}

		if strings.HasPrefix(strings.ToLower(k), reservedTagPrefix) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"tag key %q uses the reserved prefix %q", k, reservedTagPrefix)
		}

		if utf8.RuneCountInString(v) > maxTagValueLength {
			return cerrors.Newf(cerrors.InvalidArgument,
				"tag value for key %q exceeds the maximum length of %d characters", k, maxTagValueLength)
		}
	}

	return nil
}
