package pubsub

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestSeekSnapshot takes a snapshot, acknowledges its message, restores the
// state in a new mock and seeks back there.
func TestSeekSnapshot(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()

	addTopic(t, src, "orders")
	addSub(t, src, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})
	publish(src, "orders", body("acked"), body("open"))
	ack(t, src, "worker", pull(t, src, "worker")["acked"].AckID)

	made, err := src.CreateSnapshot(ctx, "keep", "worker", map[string]string{"env": "prod"})
	require.NoError(t, err)
	assert.Equal(t, "projects/test-project/topics/orders", made.Topic)

	pol, err := src.SetSnapshotIAMPolicy(ctx, "keep", &driver.PubSubIAMPolicy{
		Bindings: []driver.PubSubIAMBinding{{Role: "roles/pubsub.viewer", Members: []string{"user:a@example.com"}}},
	})
	require.NoError(t, err)

	require.NoError(t, src.SeekToSnapshot(ctx, "worker", "keep"))
	ack(t, src, "worker", pull(t, src, "worker")["open"].AckID)
	src.PruneTopicLog(testProject, "orders")

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst, _ := newTestMock()
	require.NoError(t, dst.Restore(ctx, seg))

	got, err := dst.GetSnapshot(ctx, "keep")
	require.NoError(t, err)
	assert.Equal(t, made, got)

	gotPolicy, err := dst.GetSnapshotIAMPolicy(ctx, "keep")
	require.NoError(t, err)
	assert.Equal(t, pol, gotPolicy)

	assert.Empty(t, pull(t, dst, "worker"))

	require.NoError(t, dst.SeekToSnapshot(ctx, "worker", "projects/test-project/snapshots/keep"))

	back := pull(t, dst, "worker")
	assert.Len(t, back, 1)
	assert.Contains(t, back, "open")
}

func TestSnapshotErrors(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	addTopic(t, m, "orders")
	addTopic(t, m, "other")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})
	addSub(t, m, "elsewhere", driver.PubSubSubscriptionSettings{Topic: "other"})

	create := func(name, sub string) error {
		_, err := m.CreateSnapshot(ctx, name, sub, nil)

		return err
	}

	require.NoError(t, create("keep", "worker"))
	assert.True(t, cerrors.IsAlreadyExists(create("keep", "worker")))
	assert.True(t, cerrors.IsNotFound(create("next", "missing")))
	assert.True(t, cerrors.IsInvalidArgument(create("1bad", "worker")))

	assert.True(t, cerrors.IsNotFound(m.SeekToSnapshot(ctx, "worker", "missing")))
	assert.True(t, cerrors.IsNotFound(m.SeekToSnapshot(ctx, "missing", "keep")))
	assert.True(t, cerrors.IsFailedPrecondition(m.SeekToSnapshot(ctx, "elsewhere", "keep")))
	assert.True(t, cerrors.IsNotFound(m.SeekToTime(ctx, "missing", clk.Now())))

	_, err := m.SetSnapshotIAMPolicy(ctx, "keep", &driver.PubSubIAMPolicy{Etag: "stale"})
	assert.Equal(t, driver.PubSubEtagMismatch, cerrors.ReasonOf(err))

	// A backlog this old leaves the snapshot less than an hour.
	publish(m, "orders", body("old"))
	clk.Advance(maxSnapshotLifetime - time.Minute)
	assert.True(t, cerrors.IsFailedPrecondition(create("late", "worker")))

	require.NoError(t, m.DeleteSnapshot(ctx, "keep"))
	assert.True(t, cerrors.IsNotFound(m.DeleteSnapshot(ctx, "keep")))
}

func TestListSnapshots(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})

	other := scope.WithProject(ctx, "p2")

	for _, name := range []string{"snap-b", "snap-a"} {
		_, err := m.CreateSnapshot(ctx, name, "worker", nil)
		require.NoError(t, err)
	}

	_, err := m.CreateSnapshot(other, "snap-c", "projects/test-project/subscriptions/worker", nil)
	require.NoError(t, err)

	names := func(got []driver.PubSubSnapshot, err error) []string {
		require.NoError(t, err)

		var out []string
		for i := range got {
			out = append(out, got[i].Name)
		}

		return out
	}

	assert.Equal(t, []string{"snap-a", "snap-b"}, names(m.ListSnapshots(ctx)))
	assert.Equal(t, []string{"snap-c"}, names(m.ListSnapshots(other)))
	assert.Equal(t, []string{"snap-c", "snap-a", "snap-b"}, names(m.ListSnapshots(scope.AllProjects(ctx))))
	assert.Equal(t, []string{"snap-c", "snap-a", "snap-b"}, names(m.ListTopicSnapshots(ctx, "orders")))
	_, err = m.ListTopicSnapshots(other, "orders")
	assert.True(t, cerrors.IsNotFound(err), "missing topic: %v", err)

	clk.Advance(maxSnapshotLifetime + time.Second)
	assert.Empty(t, names(m.ListSnapshots(ctx)))
}

func TestSnapshotRulesAndRecreatedTopic(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	_, err := m.CreateSnapshot(ctx, "no-sub", "", nil)
	assert.True(t, cerrors.IsInvalidArgument(err), "empty subscription: %v", err)

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})

	snap, err := m.CreateSnapshot(ctx, "snap", "worker", map[string]string{"env": "dev"})
	require.NoError(t, err)

	updated, err := m.UpdateSnapshot(ctx, "snap", &driver.PubSubSnapshot{
		Labels:     map[string]string{"env": "prod"},
		ExpireTime: clk.Now().Add(2 * time.Hour),
	}, []string{"labels", "expire_time"})
	require.NoError(t, err)
	assert.Equal(t, "prod", updated.Labels["env"])
	assert.Equal(t, clk.Now().Add(2*time.Hour).UTC(), updated.ExpireTime)

	_, err = m.UpdateSnapshot(ctx, "snap", &driver.PubSubSnapshot{ExpireTime: clk.Now().Add(8 * 24 * time.Hour)}, []string{"expireTime"})
	assert.True(t, cerrors.IsInvalidArgument(err), "expireTime past 7 days: %v", err)

	_, err = m.UpdateSnapshot(ctx, "snap", &driver.PubSubSnapshot{}, nil)
	assert.True(t, cerrors.IsInvalidArgument(err), "empty update mask: %v", err)

	_, err = m.UpdateSnapshot(ctx, "snap", &driver.PubSubSnapshot{}, []string{"name"})
	assert.True(t, cerrors.IsInvalidArgument(err), "immutable snapshot field: %v", err)

	require.NoError(t, m.DeleteTopic(ctx, "orders"))
	addTopic(t, m, "orders")
	addSub(t, m, "worker2", driver.PubSubSubscriptionSettings{Topic: "orders"})

	list, err := m.ListTopicSnapshots(ctx, "orders")
	require.NoError(t, err)
	assert.Empty(t, list, "recreated topic must not list old topic snapshots")

	err = m.SeekToSnapshot(ctx, "worker2", snap.Name)
	assert.True(t, cerrors.IsFailedPrecondition(err), "seek to deleted topic snapshot: %v", err)
}

// A snapshot keeps the messages it holds in the log until it is deleted or
// expires.
func TestPruneKeepsSnapshotMessages(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, m *Mock, advance func(time.Duration)){
		"deleted": func(t *testing.T, m *Mock, _ func(time.Duration)) {
			t.Helper()
			require.NoError(t, m.DeleteSnapshot(context.Background(), "keep"))
		},
		"expired": func(_ *testing.T, _ *Mock, advance func(time.Duration)) { advance(maxSnapshotLifetime + time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			m, clk := newTestMock()

			addTopic(t, m, "orders")
			addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})
			publish(m, "orders", body("a"))
			ack(t, m, "worker", pull(t, m, "worker")["a"].AckID)

			_, err := m.CreateSnapshot(context.Background(), "keep", "worker", nil)
			require.NoError(t, err)

			publish(m, "orders", body("b"))
			ack(t, m, "worker", pull(t, m, "worker")["b"].AckID)

			m.PruneTopicLog(testProject, "orders")
			assert.Equal(t, 1, m.TopicLog(testProject, "orders").Base)

			end(t, m, func(d time.Duration) { clk.Advance(d) })
			m.PruneTopicLog(testProject, "orders")
			assert.Equal(t, 2, m.TopicLog(testProject, "orders").Base)
		})
	}
}

// Seeks, prunes and saves run at the same time as deliveries. Run it with -race.
func TestSeekDuringPrune(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})
	publish(m, "orders", body("kept"))

	_, err := m.CreateSnapshot(ctx, "keep", "worker", nil)
	require.NoError(t, err)

	const rounds = 50

	var wg sync.WaitGroup

	wg.Go(func() {
		for i := range rounds {
			publish(m, "orders", body(strconv.Itoa(i)))

			msgs, err := m.Pull(ctx, "worker", 10)
			assert.NoError(t, err)

			for j := range msgs {
				_, err := m.Acknowledge(ctx, "worker", []string{msgs[j].AckID})
				assert.NoError(t, err)
			}

			m.PruneTopicLog(testProject, "orders")
		}
	})

	wg.Go(func() {
		for range rounds {
			assert.NoError(t, m.SeekToSnapshot(ctx, "worker", "keep"))

			_, err := snapshottest.Take(ctx, m, snapshot.Options{})
			assert.NoError(t, err)
		}
	})

	wg.Wait()

	require.NoError(t, m.SeekToSnapshot(ctx, "worker", "keep"))
	assert.Equal(t, 0, m.TopicLog(testProject, "orders").Base)
	assert.Len(t, m.TopicLog(testProject, "orders").Messages, rounds+1)
}

// TestSeekTarget seeks with the target union of subscriptions.seek.
func TestSeekTarget(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	addTopic(t, m, "orders")
	addSub(t, m, "worker", driver.PubSubSubscriptionSettings{Topic: "orders"})

	_, err := m.CreateSnapshot(ctx, "keep", "worker", nil)
	require.NoError(t, err)

	now, snap, empty, bad := clk.Now().Format(time.RFC3339Nano), "keep", "", "yesterday"

	assert.NoError(t, m.Seek(ctx, "worker", driver.PubSubSeekTarget{Snapshot: &snap}))
	assert.NoError(t, m.Seek(ctx, "worker", driver.PubSubSeekTarget{Time: &now}))

	for name, target := range map[string]driver.PubSubSeekTarget{
		"neither":  {},
		"empty":    {Snapshot: &empty},
		"both":     {Snapshot: &snap, Time: &empty},
		"bad time": {Time: &bad},
	} {
		err := m.Seek(ctx, "worker", target)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
	}
}
