package notificationhubs

import (
	"bytes"
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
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

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data.State, data2.State)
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

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	require.NoError(t, err)

	assert.True(t, bytes.Equal(data.State, data2.State))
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

	require.NoError(t, m.Restore(ctx, snapshot.Segment{State: []byte(`{}`)}))

	assert.Zero(t, m.topics.Len())
	assert.Zero(t, m.sasRules.Len())
	assert.Zero(t, m.registrations.Len())
	assert.Zero(t, m.pnsCreds.Len())
}

// A namespace gets its default rule when it is created, not when it is
// restored, so a default rule the user deleted stays deleted.
func TestRestoreKeepsDefaultRuleDeleted(t *testing.T) {
	const defaultRule = "RootManageSharedAccessKey"

	ctx := context.Background()
	src := newTestMock()

	createTestTopic(t, src, "MyNs")
	createTestTopic(t, src, "other")
	require.NoError(t, src.DeleteSASRule(ctx, "myns", defaultRule))

	want, err := src.GetSASRule(ctx, "other", defaultRule)
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	_, err = dst.GetSASRule(ctx, "MyNs", defaultRule)
	require.True(t, cerrors.IsNotFound(err), "deleted default rule after the restore: %v", err)

	got, err := dst.GetSASRule(ctx, "other", defaultRule)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}
