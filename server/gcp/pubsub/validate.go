package pubsub

import (
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/pubsublimits"
)

const (
	maxPublishCount = 1000
	maxPublishBytes = 10 << 20
)

// rejectBadID writes a 400 and returns true when id breaks the naming rules.
func rejectBadID(w http.ResponseWriter, kind, id string) bool {
	if err := pubsublimits.CheckID(kind, id); err != nil {
		writeErr(w, err)
		return true
	}

	return false
}

// validatePublish checks a publish request the way Pub/Sub does: at least one
// message, every message carrying data or attributes, and data that is valid
// base64. It returns the INVALID_ARGUMENT message, or "" when the request is fine.
func validatePublish(msgs []pubsubMessage) string {
	if len(msgs) == 0 {
		return "The value for message_count is too small. You passed 0 in the request, but the minimum value is 1."
	}

	if len(msgs) > maxPublishCount {
		return "The value for message_count is too large. You passed " + strconv.Itoa(len(msgs)) +
			" in the request, but the maximum value is 1000."
	}

	total := 0

	for i := range msgs {
		total += messageSize(&msgs[i])
		if total > maxPublishBytes {
			return "Request payload size exceeds the limit: 10485760 bytes."
		}

		if msgs[i].Data == "" && len(msgs[i].Attributes) == 0 {
			return "One or more messages is empty: a message must contain data or at least one attribute."
		}

		if _, err := base64.StdEncoding.DecodeString(msgs[i].Data); err != nil {
			return "The data field of a message must be valid base64."
		}

		if msg := checkMessageLimits(&msgs[i]); msg != "" {
			return msg
		}
	}

	return ""
}

// messageSize is what a message counts against the publish request size limit:
// its data, attributes and ordering key.
func messageSize(m *pubsubMessage) int {
	n := base64.StdEncoding.DecodedLen(len(m.Data))
	n -= len(m.Data) - len(strings.TrimRight(m.Data, "="))
	n += len(m.OrderingKey)

	for k, v := range m.Attributes {
		n += len(k) + len(v)
	}

	return n
}
