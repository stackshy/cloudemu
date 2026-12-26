package eventgrid

import (
	"bytes"
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSnapshotRestoreRoundTrip proves the Event Grid mock serializes its entire
// state, topics, subscriptions (rules), and targets, and restores it into a
// fresh mock identity-preservingly, re-deriving each rule's filter/destination.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()

	src, _ := newTestMock()

	_, err := src.CreateEventBus(ctx, driver.EventBusConfig{Name: "app-topic"})
	require.NoError(t, err)

	_, err = src.PutRule(ctx, &driver.RuleConfig{
		Name:        "sub1",
		EventBus:    "app-topic",
		Description: `{"filter":{"subjectBeginsWith":"/orders"},"destination":{"endpointType":"WebHook","properties":{"endpointUrl":"https://example.com/hook"}}}`,
	})
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data.State, data2.State)
	}

	rules, err := dst.ListRules(ctx, "app-topic")
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, "sub1", rules[0].Name)
}

// TestSnapshotEmpty confirms a fresh mock snapshots and restores without error.
func TestSnapshotEmpty(t *testing.T) {
	ctx := context.Background()

	src, _ := newTestMock()

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	require.NoError(t, err)

	assert.True(t, bytes.Equal(data.State, data2.State))
}

// TestSnapshotKeepsGridResources: domains, system topics, scope-bound event
// subscriptions and rotated topic keys come back as they were, still deliver,
// and still take changes.
func TestSnapshotKeepsGridResources(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	createTestTopic(t, src, "orders")

	topicKeys, err := src.RegenerateTopicKey(ctx, "orders", "key1")
	require.NoError(t, err)

	for _, name := range []string{"empty", "d1"} {
		_, err = src.CreateOrUpdateDomain(ctx, ref(name), driver.EventGridDomainInput{Tags: map[string]string{"env": "dev"}})
		require.NoError(t, err)
		_, err = src.CreateOrUpdateSystemTopic(ctx, ref(name), driver.EventGridSystemTopicInput{Source: accountID})
		require.NoError(t, err)
	}

	require.NoError(t, src.PutDomainTopic(ctx, ref("d1"), "t1"))
	require.NoError(t, src.PutSystemTopicSubscription(ctx, ref("d1"), hook("es1")))
	putScoped(t, src, accountID, groupID)

	domainKeys, err := src.RegenerateDomainKey(ctx, ref("d1"), "key2")
	require.NoError(t, err)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst, _ := newTestMock()

	// What the snapshot does not hold is gone after the restore.
	_, err = dst.CreateOrUpdateDomain(ctx, ref("stale"), driver.EventGridDomainInput{})
	require.NoError(t, err)
	require.NoError(t, dst.Restore(ctx, seg))

	again, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	require.NoError(t, err)
	assert.JSONEq(t, string(seg.State), string(again.State))

	gotTopicKeys, err := dst.TopicKeys(ctx, "orders")
	require.NoError(t, err)
	assert.Equal(t, topicKeys, gotTopicKeys)

	gotDomainKeys, err := dst.DomainKeys(ctx, ref("d1"))
	require.NoError(t, err)
	assert.Equal(t, domainKeys, gotDomainKeys)

	require.NoError(t, dst.GetDomainTopic(ctx, ref("d1"), "t1"))
	assert.Equal(t, 2, publishBlobEvent(t, dst))

	require.NoError(t, dst.PutDomainTopic(ctx, ref("empty"), "t2"))
	require.NoError(t, dst.PutSystemTopicSubscription(ctx, ref("empty"), hook("es2")))
	assert.Equal(t, 3, publishBlobEvent(t, dst))
}
