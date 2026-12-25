package sns

import (
	"bytes"
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSnapshotRestoreRoundTrip proves the SNS mock serializes its entire state
// and restores it into a fresh mock identity-preservingly: the topic, its
// subscriptions, and its published-message log come back under their original
// identities.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()

	src := newTestMock()

	_, err := src.CreateTopic(ctx, driver.TopicConfig{Name: "alerts"})
	require.NoError(t, err)

	_, err = src.Subscribe(ctx, driver.SubscriptionConfig{
		TopicID: "alerts", Protocol: "sqs", Endpoint: "arn:aws:sqs:us-east-1:123456789012:q",
	})
	require.NoError(t, err)

	_, err = src.Publish(ctx, driver.PublishInput{TopicID: "alerts", Message: "hello"})
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data.State, data2.State)
	}

	topic, err := dst.GetTopic(ctx, "alerts")
	require.NoError(t, err)
	require.NotNil(t, topic)

	subs, err := dst.ListSubscriptions(ctx, "alerts")
	require.NoError(t, err)
	assert.Len(t, subs, 1)
}

// TestSnapshotEmpty confirms a fresh mock snapshots and restores without error.
func TestSnapshotEmpty(t *testing.T) {
	ctx := context.Background()

	src := newTestMock()

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	require.NoError(t, err)

	assert.True(t, bytes.Equal(data.State, data2.State))
}

// TestSnapshotKeepsPendingTokenAndDataProtectionPolicy proves the pending
// http(s) confirmation token and the data protection policy survive a restore,
// so a confirmation issued before a snapshot can still be completed after it.
func TestSnapshotKeepsPendingTokenAndDataProtectionPolicy(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	_, err := src.CreateTopic(ctx, driver.TopicConfig{Name: "web"})
	require.NoError(t, err)

	sub, err := src.Subscribe(ctx, driver.SubscriptionConfig{TopicID: "web", Protocol: "http", Endpoint: "http://127.0.0.1:1/x"})
	require.NoError(t, err)
	require.NotEmpty(t, sub.ConfirmationToken)

	policy := `{"Name":"p","Version":"2021-06-01","Statement":[{}]}`
	require.NoError(t, src.PutDataProtectionPolicy(ctx, "web", policy))

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	got, err := dst.GetDataProtectionPolicy(ctx, "web")
	require.NoError(t, err)
	assert.Equal(t, policy, got)

	confirmed, err := dst.ConfirmSubscription(ctx, "web", sub.ConfirmationToken)
	require.NoError(t, err)
	assert.Equal(t, "confirmed", confirmed.Status)
}
