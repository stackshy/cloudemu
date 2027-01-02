package pubsub

import (
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// Resource fields update masks may name.
const (
	maskFieldName                  = "name"
	maskFieldTopic                 = "topic"
	maskFieldFilter                = "filter"
	maskFieldLabels                = "labels"
	maskFieldExpireTime            = "expireTime"
	maskFieldState                 = "state"
	maskFieldTags                  = "tags"
	maskFieldMessageTransforms     = "messageTransforms"
	maskFieldSatisfiesPZS          = "satisfiesPzs"
	maskFieldIngestionDataSource   = "ingestionDataSourceSettings"
	maskFieldTopicMessageRetention = "topicMessageRetentionDuration"
	maskFieldAnalyticsHubInfo      = "analyticsHubSubscriptionInfo"
)

// camelCase converts a snake_case field path to lowerCamelCase.
func camelCase(path string) string {
	parts := strings.Split(path, "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}

	return strings.Join(parts, "")
}

// parseUpdateMask normalizes update mask paths to lowerCamelCase and rejects
// empty masks, unknown field names, and dotted paths that updates do not apply.
func parseUpdateMask(resource string, fields []string) ([]string, error) {
	known := resourceFields(resource)
	out := make([]string, 0, len(fields))

	for _, raw := range fields {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}

		path := camelCase(raw)
		if !slices.Contains(known, path) {
			return nil, invalidArg("Invalid update_mask provided in the Update%sRequest: '%s' is not a known %s field.",
				resource, raw, resource)
		}

		out = append(out, path)
	}

	if len(out) == 0 {
		return nil, invalidArg("updateMask must be specified and non-empty")
	}

	return out, nil
}

// resourceFields returns the top-level fields of a Pub/Sub resource accepted in
// updateMask. Nested (dotted) paths are rejected because updates apply whole
// top-level fields only.
func resourceFields(resource string) []string {
	switch resource {
	case "Topic":
		return []string{
			maskFieldName,
			driver.PubSubTopicLabels,
			driver.PubSubTopicMessageRetention,
			driver.PubSubTopicSchemaSettings,
			driver.PubSubTopicKMSKeyName,
			driver.PubSubTopicMessageStoragePolicy,
			maskFieldState,
			maskFieldTags,
			maskFieldMessageTransforms,
			maskFieldSatisfiesPZS,
			maskFieldIngestionDataSource,
		}
	case "Subscription":
		return []string{
			maskFieldName,
			maskFieldTopic,
			maskFieldFilter,
			driver.PubSubSubscriptionMessageOrdering,
			driver.PubSubSubscriptionDetached,
			maskFieldState,
			maskFieldTags,
			maskFieldMessageTransforms,
			maskFieldTopicMessageRetention,
			maskFieldAnalyticsHubInfo,
			driver.PubSubSubscriptionAckDeadline,
			driver.PubSubSubscriptionRetryPolicy,
			driver.PubSubSubscriptionDeadLetterPolicy,
			driver.PubSubSubscriptionPushConfig,
			driver.PubSubSubscriptionBigQueryConfig,
			driver.PubSubSubscriptionCloudStorageConfig,
			driver.PubSubSubscriptionBigtableConfig,
			driver.PubSubSubscriptionLabels,
			driver.PubSubSubscriptionMessageRetention,
			driver.PubSubSubscriptionExpirationPolicy,
			driver.PubSubSubscriptionRetainAcked,
			driver.PubSubSubscriptionExactlyOnceDelivery,
		}
	case "Snapshot":
		return []string{maskFieldName, maskFieldTopic, maskFieldLabels, maskFieldExpireTime}
	}

	return nil
}
