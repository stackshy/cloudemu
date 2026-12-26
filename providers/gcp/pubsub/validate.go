package pubsub

import (
	"encoding/json"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pubsublimits"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// Limits from https://cloud.google.com/pubsub/quotas and
// https://cloud.google.com/pubsub/docs/subscription-properties.
const (
	day = 24 * time.Hour

	defaultSubRetained = 7 * day
	minExpirationTTL   = day

	maxBackoff            = 600 * time.Second
	defaultMinimumBackoff = 10 * time.Second

	minDeliveryAttempts = 5
	maxDeliveryAttempts = 100

	minAckDeadlineSeconds = 10
	maxAckDeadlineSeconds = 600

	maxFilterBytes = 256
)

func checkAckDeadline(seconds int) error {
	if seconds < minAckDeadlineSeconds || seconds > maxAckDeadlineSeconds {
		return invalidArg("ackDeadlineSeconds must be between %d and %d", minAckDeadlineSeconds, maxAckDeadlineSeconds)
	}

	return nil
}

// checkSubscription checks the settings of a subscription of project that an
// update can change, and its filter's size.
func (m *Mock) checkSubscription(project string, s *driver.PubSubSubscriptionSettings) error {
	if len(s.Filter) > maxFilterBytes {
		return invalidArg("filter must be at most %d bytes", maxFilterBytes)
	}

	for _, err := range []error{
		pubsublimits.CheckLabels(s.Labels),
		pubsublimits.CheckRetention(s.MessageRetentionDuration),
		checkExpiration(s.ExpirationPolicy, s.MessageRetentionDuration),
		checkRetryPolicy(s.RetryPolicy),
	} {
		if err != nil {
			return err
		}
	}

	return m.checkDeadLetter(project, s.DeadLetterPolicy)
}

func (m *Mock) checkDeadLetter(project string, p *driver.PubSubDeadLetterPolicy) error {
	if p == nil || p.DeadLetterTopic == "" {
		return nil
	}

	if n := p.MaxDeliveryAttempts; n != 0 && (n < minDeliveryAttempts || n > maxDeliveryAttempts) {
		return invalidArg("maxDeliveryAttempts must be between 5 and 100, got %d", n)
	}

	if topicProject, topic := resourceRef(project, p.DeadLetterTopic); !m.hasTopic(topicProject, topic) {
		return cerrors.Newf(cerrors.NotFound, "dead letter topic %s not found", topic)
	}

	return nil
}

// durationOr parses s and falls back to def when s is empty or malformed.
func durationOr(s string, def time.Duration) time.Duration {
	if d, ok := pubsublimits.ParseDuration(s); ok {
		return d
	}

	return def
}

// backoffBounds returns the retry backoff range, with ok false when the
// subscription has no retry policy and redelivers at once.
func backoffBounds(p *driver.PubSubRetryPolicy) (lo, hi time.Duration, ok bool) {
	if p == nil {
		return 0, 0, false
	}

	return durationOr(p.MinimumBackoff, defaultMinimumBackoff), durationOr(p.MaximumBackoff, maxBackoff), true
}

func checkRetryPolicy(p *driver.PubSubRetryPolicy) error {
	if p == nil {
		return nil
	}

	for _, v := range []string{p.MinimumBackoff, p.MaximumBackoff} {
		if d, ok := pubsublimits.ParseDuration(v); v != "" && (!ok || d > maxBackoff) {
			return invalidArg("retry backoff must be between 0 and 600 seconds, got %q", v)
		}
	}

	lo, hi, _ := backoffBounds(p)
	if p.MinimumBackoff != "" && p.MaximumBackoff != "" && lo > hi {
		return invalidArg("retryPolicy.minimumBackoff must not exceed maximumBackoff")
	}

	return nil
}

// checkExpiration enforces the expiration policy ttl: at least one day and at
// least the message retention duration. An absent ttl means never expire.
func checkExpiration(p *driver.PubSubExpirationPolicy, retention string) error {
	if p == nil || p.TTL == "" {
		return nil
	}

	ttl, ok := pubsublimits.ParseDuration(p.TTL)
	if !ok && !strings.HasSuffix(p.TTL, "s") {
		return invalidArg("invalid expirationPolicy.ttl %q", p.TTL)
	}

	if ok && ttl < minExpirationTTL {
		return invalidArg("expirationPolicy.ttl must be at least 1 day")
	}

	if ok && ttl < durationOr(retention, defaultSubRetained) {
		return invalidArg("expirationPolicy.ttl must be at least the message retention duration")
	}

	return nil
}

// deliveryConfigCount counts the delivery configs the subscription sets.
func deliveryConfigCount(s *driver.PubSubSubscriptionSettings) int {
	n := 0

	for _, raw := range []json.RawMessage{s.PushConfig, s.BigQueryConfig, s.CloudStorageConfig, s.BigtableConfig} {
		if configSet(raw) {
			n++
		}
	}

	return n
}

// configSet reports whether raw is a non-empty config object. Absent, null and
// {} mean "not set"; a pushConfig whose pushEndpoint is empty is the explicit
// pull marker and also counts as not set.
func configSet(raw json.RawMessage) bool {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		return false
	}

	ep, ok := m["pushEndpoint"]

	return !ok || string(ep) != `""` || len(m) != 1
}
