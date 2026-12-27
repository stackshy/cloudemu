package pubsubrules

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckDelivery(t *testing.T) {
	require.NoError(t, Rules{}.CheckDelivery(driver.GCPSubscription{}))
	require.NoError(t, Rules{}.CheckDelivery(driver.GCPSubscription{DeliveryConfigs: 1}))

	err := Rules{}.CheckDelivery(driver.GCPSubscription{DeliveryConfigs: 2})
	assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)
	assert.Equal(t, deliveryConflictMsg, cerrors.Message(err))
}

func TestCheckPull(t *testing.T) {
	require.NoError(t, Rules{}.CheckPull("s", &driver.GCPSubscription{}))

	missing := Rules{}.CheckPull("s", nil)
	assert.True(t, cerrors.IsNotFound(missing), "got %v", missing)
	assert.Equal(t, "subscription s not found", cerrors.Message(missing))

	detached := Rules{}.CheckPull("s", &driver.GCPSubscription{Detached: true})
	assert.True(t, cerrors.IsFailedPrecondition(detached), "got %v", detached)
	assert.Equal(t, "subscription s is detached", cerrors.Message(detached))
}

func TestCheckSubscriptionUpdate(t *testing.T) {
	current := driver.GCPSubscription{
		Name: "projects/p/subscriptions/s", Topic: "projects/p/topics/t", Filter: "attributes:a",
		EnableMessageOrdering: true,
	}
	fixed := []string{"name", "topic", "filter", "enableMessageOrdering", "detached"}

	same := current
	require.NoError(t, Rules{}.CheckSubscriptionUpdate(append(fixed, "labels"), &current, &same))

	// Every fixed field differs, but none is in the mask.
	other := driver.GCPSubscription{Detached: true}
	require.NoError(t, Rules{}.CheckSubscriptionUpdate([]string{"ackDeadlineSeconds"}, &current, &other))

	for _, f := range fixed {
		err := Rules{}.CheckSubscriptionUpdate([]string{"labels", f}, &current, &other)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: got %v", f, err)
		assert.Equal(t, `field "`+f+`" is immutable and cannot be updated`, cerrors.Message(err))
	}
}
