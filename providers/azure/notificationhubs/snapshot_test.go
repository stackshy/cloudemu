package notificationhubs

import (
	"bytes"
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSnapshotRestoreRoundTrip proves the Notification Hubs mock serializes its
// entire state and restores it into a fresh mock identity-preservingly.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()

	src := newTestMock()

	_, err := src.CreateTopic(ctx, driver.TopicConfig{Name: "hub"})
	require.NoError(t, err)

	_, err = src.Subscribe(ctx, driver.SubscriptionConfig{
		TopicID: "hub", Protocol: "https", Endpoint: "https://example.com/hook",
	})
	require.NoError(t, err)

	_, err = src.Publish(ctx, driver.PublishInput{TopicID: "hub", Message: "ping"})
	require.NoError(t, err)

	data, err := src.Snapshot(ctx, true)
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := dst.Snapshot(ctx, true)
	require.NoError(t, err)

	if !bytes.Equal(data, data2) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data, data2)
	}

	topic, err := dst.GetTopic(ctx, "hub")
	require.NoError(t, err)
	require.NotNil(t, topic)

	subs, err := dst.ListSubscriptions(ctx, "hub")
	require.NoError(t, err)
	assert.Len(t, subs, 1)
}

// TestSnapshotEmpty confirms a fresh mock snapshots and restores without error.
func TestSnapshotEmpty(t *testing.T) {
	ctx := context.Background()

	src := newTestMock()

	data, err := src.Snapshot(ctx, false)
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := dst.Snapshot(ctx, false)
	require.NoError(t, err)

	assert.True(t, bytes.Equal(data, data2))
}

// TestRestoreReplacesState confirms that state the snapshot does not have is
// cleared.
func TestRestoreReplacesState(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	createTestTopic(t, m, "ns1")
	createTestTopic(t, m, "ns1/hub1")
	require.NoError(t, m.SetPnsCredentials(ctx, "ns1/hub1", `{"gcmCredential":{}}`))
	_, err := m.CreateRegistration(ctx, "ns1/hub1", driver.AzureRegistration{Platform: "gcm"})
	require.NoError(t, err)

	require.NoError(t, m.Restore(ctx, []byte(`{}`)))

	assert.Zero(t, m.topics.Len())
	assert.Zero(t, m.sasRules.Len())
	assert.Zero(t, m.registrations.Len())
	assert.Zero(t, m.pnsCreds.Len())
}
