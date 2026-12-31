package notifications_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// TestDefinedTagsAreKept: a topic and a subscription keep their defined tags,
// as copies, and an update without them leaves them alone.
func TestDefinedTagsAreKept(t *testing.T) {
	m := newMock(t)
	tags := map[string]map[string]string{"ops": {"tier": "gold"}}
	want := map[string]map[string]string{"ops": {"tier": "gold"}}

	topic, err := m.CreateTopic(t.Context(), driver.TopicConfig{Name: "alerts", DefinedTags: tags})
	require.NoError(t, err)
	sub, err := m.CreateSubscription(t.Context(), driver.OCISubscriptionSpec{
		TopicID: topic.ID, CompartmentID: compartment, Protocol: "EMAIL", Endpoint: "ops@example.com", DefinedTags: tags,
	})
	require.NoError(t, err)

	tags["ops"]["tier"] = "changed"

	_, err = m.UpdateTopicAttributes(t.Context(), topic.ID, nil, nil, nil, "")
	require.NoError(t, err)

	details, ok := m.TopicDetails(topic.ID)
	require.True(t, ok)
	assert.Equal(t, want, details.DefinedTags)

	sub, err = m.GetSubscription(t.Context(), sub.ID)
	require.NoError(t, err)
	assert.Equal(t, want, sub.DefinedTags)

	sub, err = m.UpdateSubscription(t.Context(), sub.ID, driver.OCISubscriptionPatch{DefinedTags: map[string]map[string]string{}})
	require.NoError(t, err)
	assert.Empty(t, sub.DefinedTags)
}
