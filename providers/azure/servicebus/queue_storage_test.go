package servicebus

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func TestQueueStorageRefusals(t *testing.T) {
	m, _ := newTestMock()

	ttl := func(seconds int) func() error {
		return func() error {
			_, err := m.StorageMessageTTL(&seconds)
			return err
		}
	}

	update := func(receipt string, visibility int) func() error {
		return func() error {
			_, err := m.UpdateMessage(context.Background(), "ghost", "m", receipt, visibility, nil)
			return err
		}
	}

	const (
		outOfRange = "visibilitytimeout is out of range"
		badName    = "The specified resource name contains invalid characters."
	)

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "short name", Reason: "OutOfRangeInput", Message: "The specified resource name length is not within the permissible limits.",
			Call: func() error { return m.CheckStorageQueueName("q") }},
		{Name: "invalid name", Reason: "InvalidResourceName", Message: badName,
			Call: func() error { return m.CheckStorageQueueName("acct/a_bc") }},
		{Name: "zero ttl", Reason: reasonOutOfRangeParameter, Message: "messagettl is out of range", Call: ttl(0)},
		{Name: "negative ttl", Reason: reasonOutOfRangeParameter, Message: "messagettl is out of range", Call: ttl(-2)},
		{Name: "no receipt", Reason: "InvalidQueryParameterValue", Message: "popreceipt is required", Call: update("", 1)},
		{Name: "negative visibility", Reason: reasonOutOfRangeParameter, Message: outOfRange, Call: update("r", -1)},
		{Name: "long visibility", Reason: reasonOutOfRangeParameter, Message: outOfRange, Call: update("r", maxStorageVisibility+1)},
	})
}

func TestQueueStorageDefaults(t *testing.T) {
	m, _ := newTestMock()

	ttl, err := m.StorageMessageTTL(nil)
	require.NoError(t, err)
	assert.Equal(t, 7*24*60*60, ttl)

	never := -1
	ttl, err = m.StorageMessageTTL(&never)
	require.NoError(t, err)
	assert.Equal(t, never, ttl)
}

func TestStorageQueueAgain(t *testing.T) {
	m, _ := newTestMock()

	info, err := m.CreateQueue(context.Background(), driver.QueueConfig{Name: "orders", Metadata: map[string]string{"a": "b"}})
	require.NoError(t, err)

	url, err := m.StorageQueueURL("orders")
	require.NoError(t, err)
	assert.Equal(t, info.URL, url)

	require.NoError(t, m.CheckStorageQueueAgain(url, map[string]string{"a": "b"}))

	err = m.CheckStorageQueueAgain(url, nil)
	assert.True(t, cerrors.IsAlreadyExists(err))
	assert.Equal(t, "The specified queue already exists.", cerrors.Message(err))

	_, err = m.StorageQueueURL("ghost")
	assert.True(t, cerrors.IsNotFound(err))
}

func TestQueueMetadataNameValidation(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateQueue(ctx, driver.QueueConfig{Name: "metaq", Metadata: map[string]string{"": "x"}})
	assert.True(t, cerrors.IsInvalidArgument(err), "CreateQueue empty key: err = %v", err)
	assert.Equal(t, "EmptyMetadataKey", cerrors.ReasonOf(err), "CreateQueue empty key")

	for _, bad := range []string{"1bad", "has-dash", "has.dot", "has space"} {
		_, err := m.CreateQueue(ctx, driver.QueueConfig{Name: "metaq", Metadata: map[string]string{bad: "x"}})
		assert.True(t, cerrors.IsInvalidArgument(err), "CreateQueue key %q: err = %v", bad, err)
		assert.Equal(t, "InvalidMetadata", cerrors.ReasonOf(err), "CreateQueue key %q", bad)
	}

	info, err := m.CreateQueue(ctx, driver.QueueConfig{Name: "metaq", Metadata: map[string]string{"_good_1": "ok"}})
	require.NoError(t, err)

	err = m.SetQueueMetadata(ctx, info.URL, map[string]string{"": "x"})
	assert.True(t, cerrors.IsInvalidArgument(err), "SetQueueMetadata empty key: err = %v", err)
	assert.Equal(t, "EmptyMetadataKey", cerrors.ReasonOf(err), "SetQueueMetadata empty key")

	for _, bad := range []string{"1bad", "bad-name", "bad.name"} {
		err = m.SetQueueMetadata(ctx, info.URL, map[string]string{bad: "x"})
		assert.True(t, cerrors.IsInvalidArgument(err), "SetQueueMetadata key %q: err = %v", bad, err)
		assert.Equal(t, "InvalidMetadata", cerrors.ReasonOf(err), "SetQueueMetadata key %q", bad)
	}

	meta, err := m.GetQueueMetadata(ctx, info.URL)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"_good_1": "ok"}, meta.Metadata)
}
