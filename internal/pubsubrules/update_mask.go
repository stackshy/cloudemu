package pubsubrules

import (
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pubsubschema"
)

// Resource fields the update rules name.
const (
	fieldName              = "name"
	fieldTopic             = "topic"
	fieldFilter            = "filter"
	fieldMessageOrdering   = "enableMessageOrdering"
	fieldDetached          = "detached"
	fieldLabels            = "labels"
	fieldExpireTime        = "expireTime"
	fieldState             = "state"
	fieldTags              = "tags"
	fieldMessageTransforms = "messageTransforms"
	fieldMessageRetention  = "messageRetentionDuration"
)

// ParseUpdateMask splits a comma-separated field mask. The paths are returned
// in lowerCamelCase, whichever spelling the client used. An empty mask, or a
// path that is not a field of the resource, is refused.
func (Rules) ParseUpdateMask(resource, mask string) ([]string, error) {
	parts := strings.Split(mask, ",")
	out := make([]string, 0, len(parts))

	for _, raw := range parts {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}

		path := pubsubschema.CamelCase(raw)
		if field, _, _ := strings.Cut(path, "."); !slices.Contains(resourceFields(resource), field) {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"Invalid update_mask provided in the Update%sRequest: '%s' is not a known %s field.",
				resource, raw, resource)
		}

		out = append(out, path)
	}

	if len(out) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "updateMask must be specified and non-empty")
	}

	return out, nil
}

// resourceFields returns the fields of a Pub/Sub resource, modeled here or not.
func resourceFields(resource string) []string {
	switch resource {
	case "Topic":
		return []string{
			fieldName, fieldLabels, fieldMessageRetention, "schemaSettings", "kmsKeyName", "messageStoragePolicy",
			fieldState, fieldTags, fieldMessageTransforms, "satisfiesPzs", "ingestionDataSourceSettings",
		}
	case "Subscription":
		return []string{
			fieldName, fieldTopic, fieldFilter, fieldMessageOrdering, fieldDetached, fieldState, fieldTags,
			fieldMessageTransforms, "topicMessageRetentionDuration", "analyticsHubSubscriptionInfo",
			"ackDeadlineSeconds", "retryPolicy", "deadLetterPolicy", "pushConfig", "bigqueryConfig",
			"cloudStorageConfig", "bigtableConfig", fieldLabels, fieldMessageRetention, "expirationPolicy",
			"retainAckedMessages", "enableExactlyOnceDelivery",
		}
	case "Snapshot":
		return []string{fieldName, fieldTopic, fieldLabels, fieldExpireTime}
	}

	return nil
}
