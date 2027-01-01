package pubsub

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// The naming, label, retention and message limits, from
// https://cloud.google.com/pubsub/quotas and
// https://cloud.google.com/pubsub/docs/labels.
const (
	// reservedPrefix starts the ids and attribute keys only Google may use.
	reservedPrefix = "goog"

	minRetention = 10 * time.Minute
	maxRetention = 31 * day
	// maxDuration is the longest duration any setting accepts.
	maxDuration = 12 * maxRetention

	minIDLen = 3
	maxIDLen = 255

	maxLabels    = 64
	maxLabelRune = 63

	maxPublishCount    = 1000
	maxPublishBytes    = 10 << 20
	maxAttributes      = 100
	maxAttrKeyBytes    = 256
	maxAttrValueBytes  = 1024
	maxOrderingKeySize = 1024
)

// idPattern is the Pub/Sub id grammar: a letter followed by letters, digits
// and - _ . ~ + %.
var idPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9\-_.~+%]*$`)

// checkID enforces the Pub/Sub naming rules on the id of a resource of kind,
// such as "topic".
func checkID(kind, id string) error {
	switch {
	case len(id) < minIDLen || len(id) > maxIDLen:
		return invalidArg("Invalid resource name: %s id must be between 3 and 255 characters", kind)
	case !idPattern.MatchString(id):
		return invalidArg("Invalid resource name: %s id must start with a letter and contain only letters, numbers and - _ . ~ + %%", kind)
	case strings.HasPrefix(strings.ToLower(id), reservedPrefix):
		return invalidArg("Invalid resource name: %s id must not start with the reserved prefix 'goog'", kind)
	}

	return nil
}

// checkRetention enforces the message retention range. An empty duration is
// not set.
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

// parseProtoDuration reads a protobuf JSON duration such as "600s" or "1.5s"
// without bounding it to time.Duration.
func parseProtoDuration(s string) (*durationpb.Duration, bool) {
	if s == "" {
		return nil, false
	}

	raw, err := json.Marshal(s)
	if err != nil {
		return nil, false
	}

	var pb durationpb.Duration
	if err := protojson.Unmarshal(raw, &pb); err != nil {
		return nil, false
	}

	if pb.GetSeconds() < 0 || pb.GetNanos() < 0 || pb.CheckValid() != nil {
		return nil, false
	}

	return &pb, true
}

// durationLess reports whether a < b for non-negative protobuf durations.
func durationLess(a, b *durationpb.Duration) bool {
	if a.GetSeconds() != b.GetSeconds() {
		return a.GetSeconds() < b.GetSeconds()
	}

	return a.GetNanos() < b.GetNanos()
}

// parseDuration reads a protobuf JSON duration such as "600s" or "1.5s".
func parseDuration(s string) (time.Duration, bool) {
	pb, ok := parseProtoDuration(s)
	if !ok || pb.GetSeconds() > int64(maxDuration/time.Second) {
		return 0, false
	}

	d := pb.AsDuration()
	if d > maxDuration {
		return 0, false
	}

	return d, true
}

// checkLabels enforces the label count and the label grammar.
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

// checkMessages checks a client's publish the way Pub/Sub does: at least one
// message, each with data or attributes, all within the request and message
// limits.
func checkMessages(msgs []driver.PubSubMessage) error {
	if len(msgs) == 0 {
		return invalidArg("The value for message_count is too small. You passed 0 in the request, but the minimum value is 1.")
	}

	if len(msgs) > maxPublishCount {
		return invalidArg("The value for message_count is too large. You passed %d in the request, but the maximum value is %d.",
			len(msgs), maxPublishCount)
	}

	total := 0

	for i := range msgs {
		total += messageSize(&msgs[i])
		if total > maxPublishBytes {
			return invalidArg("Request payload size exceeds the limit: %d bytes.", maxPublishBytes)
		}

		if msgs[i].Data == "" && len(msgs[i].Attributes) == 0 {
			return invalidArg("One or more messages is empty: a message must contain data or at least one attribute.")
		}

		if err := checkMessageLimits(&msgs[i]); err != nil {
			return err
		}
	}

	return nil
}

func checkMessageLimits(m *driver.PubSubMessage) error {
	if len(m.Attributes) > maxAttributes {
		return invalidArg("A message can have at most %d attributes.", maxAttributes)
	}

	for k, v := range m.Attributes {
		switch {
		case k == "" || len(k) > maxAttrKeyBytes:
			return invalidArg("Attribute keys must be between 1 and %d bytes.", maxAttrKeyBytes)
		case strings.HasPrefix(k, reservedPrefix):
			return invalidArg("Attribute keys must not start with '%s': %s", reservedPrefix, k)
		case len(v) > maxAttrValueBytes:
			return invalidArg("Attribute values must be at most %d bytes.", maxAttrValueBytes)
		}
	}

	if len(m.OrderingKey) > maxOrderingKeySize {
		return invalidArg("The ordering key must be at most %d bytes.", maxOrderingKeySize)
	}

	return nil
}

// messageSize is what a message counts against the publish request size limit.
func messageSize(m *driver.PubSubMessage) int {
	n := len(m.Data) + len(m.OrderingKey)

	for k, v := range m.Attributes {
		n += len(k) + len(v)
	}

	return n
}
