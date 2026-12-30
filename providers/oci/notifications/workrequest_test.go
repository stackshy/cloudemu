package notifications

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestTopicOperations: an update records a work request only when it moves the
// topic to another compartment.
func TestTopicOperations(t *testing.T) {
	m := New(config.NewOptions())
	in := scope.Scope{Compartment: "ocid1.compartment.oc1..a"}
	topic := &driver.TopicInfo{ID: "ocid1.onstopic.oc1.iad.t", Scope: in}

	_, ok := m.updateTopicIfMatchOperation(t.Context(), driver.TopicConfig{}, "", topic)
	assert.False(t, ok)

	moved, ok := m.updateTopicIfMatchOperation(t.Context(), driver.TopicConfig{Scope: in}, "", topic)
	assert.True(t, ok)
	assert.Equal(t, "CHANGE_TOPIC_COMPARTMENT", moved.Type)
	assert.Equal(t, in.Compartment, moved.Parent)

	deleted, ok := m.deleteTopicIfMatchOperation(t.Context(), topic.ID, "", topic)
	assert.True(t, ok)
	assert.Equal(t, "DELETE_TOPIC", deleted.Type)
	assert.Equal(t, topic.ID, deleted.Target)
	assert.Equal(t, ociwork.Deleted, deleted.Resources[0].Action)
}
