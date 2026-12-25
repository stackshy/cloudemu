package pubsub

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Limits from https://cloud.google.com/pubsub/quotas,
// https://cloud.google.com/pubsub/docs/subscription-properties and
// https://cloud.google.com/pubsub/docs/labels.
const (
	day = 24 * time.Hour

	minRetention       = 10 * time.Minute
	maxRetention       = 31 * day
	defaultSubRetained = 7 * day
	minExpirationTTL   = day

	maxBackoff            = 600 * time.Second
	defaultMinimumBackoff = 10 * time.Second

	minDeliveryAttempts = 5
	maxDeliveryAttempts = 100

	maxFilterBytes = 256

	maxLabels    = 64
	maxLabelRune = 63

	maxAttributes      = 100
	maxAttrKeyBytes    = 256
	maxAttrValueBytes  = 1024
	maxOrderingKeySize = 1024

	// maxDurationSeconds is the largest protobuf Duration, about 10,000 years.
	maxDurationSeconds = 315_576_000_000
)

// durationSeconds is the number in a non-negative protobuf JSON duration:
// seconds with up to nine fractional digits.
var durationSeconds = regexp.MustCompile(`^[0-9]+(\.[0-9]{1,9})?$`)

func invalidArg(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

// parseDuration reads a non-negative protobuf JSON duration such as "600s" or
// "1.5s". One longer than a time.Duration can hold is capped to its maximum.
func parseDuration(s string) (time.Duration, bool) {
	secs, ok := strings.CutSuffix(s, "s")
	if !ok || !durationSeconds.MatchString(secs) {
		return 0, false
	}

	f, err := strconv.ParseFloat(secs, 64)
	if err != nil || f > maxDurationSeconds {
		return 0, false
	}

	if f >= time.Duration(math.MaxInt64).Seconds() {
		return math.MaxInt64, true
	}

	return time.Duration(f * float64(time.Second)), true
}

// durationOr parses s and falls back to def when s is empty or malformed.
func durationOr(s string, def time.Duration) time.Duration {
	if d, ok := parseDuration(s); ok {
		return d
	}

	return def
}

func checkRetention(s string) error {
	if s == "" {
		return nil
	}

	d, ok := parseDuration(s)
	if !ok || d < minRetention || d > maxRetention {
		return invalidArg("messageRetentionDuration must be between 10 minutes and 31 days, got %q", s)
	}

	return nil
}

func checkLabels(labels map[string]string) error {
	if len(labels) > maxLabels {
		return invalidArg("a resource can have at most %d labels, got %d", maxLabels, len(labels))
	}

	for k, v := range labels {
		first, _ := utf8.DecodeRuneInString(k)
		if k == "" || !isLabelLetter(first) || !validLabelText(k) {
			return invalidArg("invalid label key %q: it must start with a lowercase letter and contain "+
				"at most 63 lowercase letters, digits, underscores or dashes", k)
		}

		if !validLabelText(v) {
			return invalidArg("invalid value for label %q: at most 63 lowercase letters, digits, underscores or dashes", k)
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

// checkMessageLimits enforces the per-message attribute and ordering key limits
// and returns the INVALID_ARGUMENT message, or "" when the message is fine.
func checkMessageLimits(m *pubsubMessage) string {
	if len(m.Attributes) > maxAttributes {
		return "A message can have at most 100 attributes."
	}

	for k, v := range m.Attributes {
		switch {
		case k == "" || len(k) > maxAttrKeyBytes:
			return "Attribute keys must be between 1 and 256 bytes."
		case strings.HasPrefix(k, reservedIDPrefix):
			return "Attribute keys must not start with 'goog': " + k
		case len(v) > maxAttrValueBytes:
			return "Attribute values must be at most 1024 bytes."
		}
	}

	if len(m.OrderingKey) > maxOrderingKeySize {
		return "The ordering key must be at most 1024 bytes."
	}

	return ""
}

// retryPolicyJSON is the parsed subscription.retryPolicy.
type retryPolicyJSON struct {
	MinimumBackoff string `json:"minimumBackoff"`
	MaximumBackoff string `json:"maximumBackoff"`
}

// backoffBounds returns the retry backoff range, with ok false when the
// subscription has no retry policy (redeliver immediately).
func backoffBounds(raw json.RawMessage) (lo, hi time.Duration, ok bool) {
	var p *retryPolicyJSON
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil || p == nil {
		return 0, 0, false
	}

	return durationOr(p.MinimumBackoff, defaultMinimumBackoff), durationOr(p.MaximumBackoff, maxBackoff), true
}

func checkRetryPolicy(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}

	var p *retryPolicyJSON
	if err := json.Unmarshal(raw, &p); err != nil {
		return invalidArg("invalid retryPolicy")
	}

	if p == nil {
		return nil
	}

	for _, v := range []string{p.MinimumBackoff, p.MaximumBackoff} {
		if !validBackoff(v) {
			return invalidArg("retry backoff must be between 0 and 600 seconds, got %q", v)
		}
	}

	lo, hi, _ := backoffBounds(raw)
	if p.MinimumBackoff != "" && p.MaximumBackoff != "" && lo > hi {
		return invalidArg("retryPolicy.minimumBackoff must not exceed maximumBackoff")
	}

	return nil
}

func validBackoff(v string) bool {
	d, ok := parseDuration(v)

	return v == "" || (ok && d <= maxBackoff)
}

// checkExpiration enforces the expiration policy ttl: at least one day and at
// least the message retention duration. An absent ttl means never expire.
func checkExpiration(raw json.RawMessage, retention string) error {
	if len(raw) == 0 {
		return nil
	}

	var p struct {
		TTL string `json:"ttl"`
	}

	if err := json.Unmarshal(raw, &p); err != nil {
		return invalidArg("invalid expirationPolicy")
	}

	if p.TTL == "" {
		return nil
	}

	ttl, ok := parseDuration(p.TTL)
	if !ok || ttl < minExpirationTTL {
		return invalidArg("invalid expirationPolicy.ttl %q: it must be a duration of at least 1 day, such as \"86400s\"", p.TTL)
	}

	if ttl < durationOr(retention, defaultSubRetained) {
		return invalidArg("expirationPolicy.ttl must be at least the message retention duration")
	}

	return nil
}
