package pubsub

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/pubsublimits"
)

// Message limits from https://cloud.google.com/pubsub/quotas.
const (
	maxAttributes      = 100
	maxAttrKeyBytes    = 256
	maxAttrValueBytes  = 1024
	maxOrderingKeySize = 1024
)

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
		case strings.HasPrefix(k, pubsublimits.ReservedPrefix):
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
