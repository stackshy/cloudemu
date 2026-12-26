// Package pubsublimits holds the naming, label and retention rules that Pub/Sub
// topics, schemas, subscriptions and snapshots share
// (https://cloud.google.com/pubsub/quotas and
// https://cloud.google.com/pubsub/docs/labels).
package pubsublimits

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	// ReservedPrefix starts the ids and attribute keys only Google may use.
	ReservedPrefix = "goog"

	day = 24 * time.Hour

	minRetention = 10 * time.Minute
	maxRetention = 31 * day
	// maxDuration is the longest duration any setting accepts.
	maxDuration = 12 * maxRetention

	minIDLen = 3
	maxIDLen = 255

	maxLabels    = 64
	maxLabelRune = 63
)

// idPattern is the Pub/Sub id grammar: a letter followed by letters, digits
// and - _ . ~ + %.
var idPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9\-_.~+%]*$`)

// CheckID enforces the Pub/Sub naming rules on the id of a resource of kind,
// such as "topic".
func CheckID(kind, id string) error {
	switch {
	case len(id) < minIDLen || len(id) > maxIDLen:
		return invalid("Invalid resource name: %s id must be between 3 and 255 characters", kind)
	case !idPattern.MatchString(id):
		return invalid("Invalid resource name: %s id must start with a letter and contain only letters, numbers and - _ . ~ + %%", kind)
	case strings.HasPrefix(strings.ToLower(id), ReservedPrefix):
		return invalid("Invalid resource name: %s id must not start with the reserved prefix 'goog'", kind)
	}

	return nil
}

// CheckRetention enforces the message retention range. An empty duration is
// not set.
func CheckRetention(s string) error {
	if s == "" {
		return nil
	}

	d, ok := ParseDuration(s)
	if !ok || d < minRetention || d > maxRetention {
		return invalid("messageRetentionDuration must be between 10 minutes and 31 days, got %q", s)
	}

	return nil
}

// ParseDuration reads a protobuf JSON duration such as "600s" or "1.5s".
func ParseDuration(s string) (time.Duration, bool) {
	secs, ok := strings.CutSuffix(s, "s")
	if !ok {
		return 0, false
	}

	f, err := strconv.ParseFloat(secs, 64)
	if err != nil || f < 0 || f > maxDuration.Seconds() {
		return 0, false
	}

	return time.Duration(f * float64(time.Second)), true
}

// CheckLabels enforces the label count and the label grammar.
func CheckLabels(labels map[string]string) error {
	if len(labels) > maxLabels {
		return invalid("a resource can have at most %d labels, got %d", maxLabels, len(labels))
	}

	for k, v := range labels {
		first, _ := utf8.DecodeRuneInString(k)
		if k == "" || !isLabelLetter(first) || !validLabelText(k) {
			return invalid("invalid label key %q: it must start with a lowercase letter and contain "+
				"at most 63 lowercase letters, digits, underscores or dashes", k)
		}

		if !validLabelText(v) {
			return invalid("invalid value for label %q: at most 63 lowercase letters, digits, underscores or dashes", k)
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

func invalid(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}
