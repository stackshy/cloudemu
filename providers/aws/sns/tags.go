package sns

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
)

// TagTopic adds or overwrites tags on a topic (SNS TagResource).
func (m *Mock) TagTopic(_ context.Context, topicName string, tags map[string]string) error {
	found, _ := m.topics.Mutate(topicName, func(p **topicData) error {
		td := *p
		if td.info.Tags == nil {
			td.info.Tags = make(map[string]string, len(tags))
		}

		for k, v := range tags {
			td.info.Tags[k] = v
		}

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "topic %q not found", topicName)
	}

	return nil
}

// UntagTopic removes tags by key from a topic (SNS UntagResource).
func (m *Mock) UntagTopic(_ context.Context, topicName string, keys []string) error {
	found, _ := m.topics.Mutate(topicName, func(p **topicData) error {
		for _, k := range keys {
			delete((*p).info.Tags, k)
		}

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "topic %q not found", topicName)
	}

	return nil
}

// ListTopicTags returns a topic's tags (SNS ListTagsForResource).
func (m *Mock) ListTopicTags(_ context.Context, topicName string) (map[string]string, error) {
	td, ok := m.topics.Get(topicName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", topicName)
	}

	out := make(map[string]string, len(td.info.Tags))
	for k, v := range td.info.Tags {
		out[k] = v
	}

	return out, nil
}
