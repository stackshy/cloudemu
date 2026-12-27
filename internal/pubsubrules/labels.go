package pubsubrules

import (
	"unicode"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Limits from https://cloud.google.com/pubsub/docs/labels.
const (
	maxLabels    = 64
	maxLabelRune = 63
)

// CheckLabels enforces the label count, key and value limits.
func (Rules) CheckLabels(labels map[string]string) error {
	if len(labels) > maxLabels {
		return cerrors.Newf(cerrors.InvalidArgument, "a resource can have at most %d labels, got %d", maxLabels, len(labels))
	}

	for k, v := range labels {
		first, _ := utf8.DecodeRuneInString(k)
		if k == "" || !isLabelLetter(first) || !validLabelText(k) {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid label key %q: it must start with a lowercase letter and contain "+
				"at most 63 lowercase letters, digits, underscores or dashes", k)
		}

		if !validLabelText(v) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"invalid value for label %q: at most 63 lowercase letters, digits, underscores or dashes", k)
		}
	}

	return nil
}

func isLabelLetter(r rune) bool {
	return unicode.IsLetter(r) && !unicode.IsUpper(r)
}

func validLabelText(s string) bool {
	if utf8.RuneCountInString(s) > maxLabelRune {
		return false
	}

	for _, r := range s {
		if !isLabelLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' {
			return false
		}
	}

	return true
}
