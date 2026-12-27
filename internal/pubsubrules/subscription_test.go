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
