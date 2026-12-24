package pubsub

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxResourceIDLen = 255
	maxPublishCount  = 1000
	maxPublishBytes  = 10 << 20
	minResourceIDLen = 3
	reservedIDPrefix = "goog"
)

// resourceIDPattern is the Pub/Sub id grammar for topics, subscriptions and
// snapshots: a letter followed by letters, digits and - _ . ~ + %.
var resourceIDPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9\-_.~+%]*$`)

// validateResourceID enforces the Pub/Sub naming rules and returns the
// INVALID_ARGUMENT message to report, or "" when the id is valid.
func validateResourceID(kind, id string) string {
	switch {
	case len(id) < minResourceIDLen || len(id) > maxResourceIDLen:
		return "Invalid resource name: " + kind + " id must be between 3 and 255 characters"
	case !resourceIDPattern.MatchString(id):
		return "Invalid resource name: " + kind + " id must start with a letter and contain only " +
			"letters, numbers and - _ . ~ + %"
	case strings.HasPrefix(strings.ToLower(id), reservedIDPrefix):
		return "Invalid resource name: " + kind + " id must not start with the reserved prefix 'goog'"
	}

	return ""
}

// rejectBadID writes a 400 and returns true when id breaks the naming rules.
func rejectBadID(w http.ResponseWriter, kind, id string) bool {
	if msg := validateResourceID(kind, id); msg != "" {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, msg)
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

// deliveryConfigCount counts how many of the mutually exclusive delivery
// configs (push, BigQuery, Cloud Storage, Bigtable) the subscription sets.
func deliveryConfigCount(s *subscription) int {
	n := 0

	for _, raw := range []json.RawMessage{s.PushConfig, s.BigqueryConfig, s.CloudStorageConfig, s.BigtableConfig} {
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

	if ep, ok := m["pushEndpoint"]; ok && string(ep) == `""` && len(m) == 1 {
		return false
	}

	return true
}

const deliveryConflictMsg = "Only one of push_config, bigquery_config, cloud_storage_config or bigtable_config may be set."
