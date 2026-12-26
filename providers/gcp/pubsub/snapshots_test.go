package pubsub

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testTopic = "projects/test-project/topics/top"

func snapshotConfig(name string, acked map[int]bool) *driver.GCPSnapshotConfig {
	return &driver.GCPSnapshotConfig{
		Name: name, Subscription: "projects/test-project/subscriptions/sub", Labels: map[string]string{"k": "v"},
		Cursor: &driver.GCPCursor{Topic: testTopic, Acked: acked},
	}
}

func TestCreateSnapshotRules(t *testing.T) {
	ctx := context.Background()
	m, clock := newTestMock()

	// Every rule is broken at once, so the order of the checks shows.
	cfg := &driver.GCPSnapshotConfig{Name: "snap", Subscription: "", Labels: map[string]string{"Bad": ""}}
	_, err := m.CreateSnapshot(ctx, cfg)
	wantErr(t, err, cerrors.InvalidArgument,
		`invalid subscription "": it is required, in the form projects/{project}/subscriptions/{subscription}`)

	cfg.Subscription = "projects/test-project/subscriptions/sub"
	_, err = m.CreateSnapshot(ctx, cfg)
	wantErr(t, err, cerrors.InvalidArgument, `invalid label key "Bad": it must start with a lowercase letter and contain `+
		"at most 63 lowercase letters, digits, underscores or dashes")

	cfg.Labels = nil
	_, err = m.CreateSnapshot(ctx, cfg)
	wantErr(t, err, cerrors.NotFound, "subscription sub not found")

	good := snapshotConfig("snap", nil)
	snap, err := m.CreateSnapshot(ctx, good)
	require.NoError(t, err)
	assert.Equal(t, clock.Now().UTC().Add(snapshotTTL), snap.ExpireTime)
	assert.Equal(t, testTopic, snap.Topic)

	good.Cursor.OldestUnacked = snapshotTTL
	_, err = m.CreateSnapshot(ctx, good)
	wantErr(t, err, cerrors.AlreadyExists, "snapshot snap already exists")

	good.Name = "late"
	_, err = m.CreateSnapshot(ctx, good)
	wantErr(t, err, cerrors.FailedPrecondition,
		"the subscription's backlog is too old: the snapshot would expire in less than 1 hour")

	clock.Advance(snapshotTTL + time.Second)

	_, err = m.GetSnapshot(ctx, "snap")
	wantErr(t, err, cerrors.NotFound, "snapshot snap not found")
}

func TestCreateSnapshotOnce(t *testing.T) {
	m, _ := newTestMock()

	var (
		wg      sync.WaitGroup
		created atomic.Int32
	)

	for range 20 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			if _, err := m.CreateSnapshot(context.Background(), snapshotConfig("snap", nil)); err == nil {
				created.Add(1)
			}
		}()
	}

	wg.Wait()
	assert.Equal(t, int32(1), created.Load())
}

func TestUpdateSnapshot(t *testing.T) {
	ctx := context.Background()
	m, clock := newTestMock()

	snap, err := m.CreateSnapshot(ctx, snapshotConfig("snap", nil))
	require.NoError(t, err)

	late := clock.Now().Add(snapshotTTL + time.Hour).UTC().Format(time.RFC3339)

	for msg, up := range map[string]driver.GCPSnapshotUpdate{
		`field "topic" of a snapshot cannot be updated: only labels and expireTime can`: {Fields: []string{"topic"}},
		`invalid snapshot.expireTime "soon": it must be an RFC 3339 timestamp`: {
			Fields: []string{"labels", "expireTime"}, ExpireTime: "soon"},
		`invalid snapshot.expireTime "` + late + `": a snapshot lives at most 7 days, until ` +
			snap.ExpireTime.Format(time.RFC3339Nano): {Fields: []string{"expireTime"}, ExpireTime: late},
	} {
		_, err = m.UpdateSnapshot(ctx, "snap", &up)
		wantErr(t, err, cerrors.InvalidArgument, msg)
	}

	_, err = m.UpdateSnapshot(ctx, "none", &driver.GCPSnapshotUpdate{})
	wantErr(t, err, cerrors.NotFound, "snapshot none not found")

	// A refused update changed nothing, and a returned map is a copy.
	got, err := m.GetSnapshot(ctx, "snap")
	require.NoError(t, err)
	assert.Equal(t, snap, got)

	got.Labels["k"] = "changed"
	got, err = m.GetSnapshot(ctx, "snap")
	require.NoError(t, err)
	assert.Equal(t, "v", got.Labels["k"])
}

func TestResolveSeek(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateSnapshot(ctx, snapshotConfig("snap", map[int]bool{0: true}))
	require.NoError(t, err)

	empty, name, none, when, bad := "", "snap", "none", "2026-01-02T03:04:05Z", "later"
	at := &driver.GCPCursor{Topic: testTopic}
	end := 1

	got, err := m.ResolveSeek(ctx, &driver.GCPSeek{Snapshot: &name, Cursor: at})
	require.NoError(t, err)
	assert.Equal(t, map[int]bool{0: true}, got.Acked)

	got, err = m.ResolveSeek(ctx, &driver.GCPSeek{Time: &when, Cursor: at})
	require.NoError(t, err)
	assert.Nil(t, got.Acked)
	assert.Equal(t, 2026, got.Time.Year())

	const otherTopic = "the snapshot's topic does not match the subscription's topic"

	for _, tc := range []struct {
		seek driver.GCPSeek
		code cerrors.Code
		msg  string
	}{
		{driver.GCPSeek{Time: &empty, Snapshot: &empty}, cerrors.InvalidArgument,
			"oneof field 'target' is already set: only one of time and snapshot may be specified"},
		{driver.GCPSeek{Subscription: "sub", Time: &bad}, cerrors.NotFound, "subscription sub not found"},
		{driver.GCPSeek{Cursor: at}, cerrors.InvalidArgument, "seek requires time or snapshot"},
		{driver.GCPSeek{Snapshot: &none, Cursor: at}, cerrors.NotFound, "snapshot not found"},
		{driver.GCPSeek{Snapshot: &name, Cursor: &driver.GCPCursor{Topic: testTopic + "2"}},
			cerrors.FailedPrecondition, otherTopic},
		{driver.GCPSeek{Snapshot: &name, Cursor: &driver.GCPCursor{Topic: testTopic, End: &end}},
			cerrors.FailedPrecondition, otherTopic},
	} {
		_, err = m.ResolveSeek(ctx, &tc.seek)
		wantErr(t, err, tc.code, tc.msg)
	}

	_, err = m.ResolveSeek(ctx, &driver.GCPSeek{Time: &bad, Cursor: at})
	assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)
}

func TestReleaseMessages(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	assert.False(t, m.SnapshotsHold(testTopic, 0))
	assert.Equal(t, 5, m.ReleaseMessages(testTopic, 0, 5), "no snapshot holds anything")

	_, err := m.CreateSnapshot(ctx, snapshotConfig("one", map[int]bool{0: true, 1: true, 2: true, 4: true}))
	require.NoError(t, err)
	_, err = m.CreateSnapshot(ctx, snapshotConfig("two", map[int]bool{0: true, 1: true}))
	require.NoError(t, err)

	assert.Equal(t, 2, m.ReleaseMessages(testTopic, 0, 5))
	assert.True(t, m.SnapshotsHold(testTopic, 2))

	rec, _ := m.snapshots.Get("test-project/one")
	assert.Equal(t, map[int]bool{2: true, 4: true}, rec.Acked)
}

// TestNativeStateRoundTrip saves and restores schemas and snapshots with their
// policies, deleted revisions and the end of a deleted topic's log.
func TestNativeStateRoundTrip(t *testing.T) {
	ctx := projectctx.WithProject(context.Background(), "p2")
	m, _ := newTestMock()

	first, err := m.CreateSchema(ctx, "sch", schemaTypeAvro, avroString)
	require.NoError(t, err)
	_, err = m.CommitSchema(ctx, "sch", schemaTypeAvro, avroInt)
	require.NoError(t, err)
	_, err = m.DeleteSchemaRevision(ctx, "sch@"+first.RevisionID, "")
	require.NoError(t, err)

	_, err = m.CreateSnapshot(ctx, snapshotConfig("snap", map[int]bool{0: true}))
	require.NoError(t, err)
	m.EndTopicSnapshots(testTopic, 3)

	pol := &driver.GCPPolicy{Version: 1, Etag: "e", Bindings: []driver.GCPBinding{{Role: "r", Members: []string{"allUsers"}}}}
	require.NoError(t, m.SetSchemaPolicy(ctx, "sch", pol))
	require.NoError(t, m.SetSnapshotPolicy(ctx, "snap", pol))

	data, err := m.Snapshot(ctx, false)
	require.NoError(t, err)

	restored, _ := newTestMock()
	_, err = restored.CreateSchema(ctx, "stale", schemaTypeAvro, avroString)
	require.NoError(t, err)
	require.NoError(t, restored.Restore(ctx, data))

	assert.Equal(t, m.schemas.All(), restored.schemas.All())
	assert.Equal(t, m.snapshots.All(), restored.snapshots.All())

	got, err := restored.GetSchemaPolicy(ctx, "sch")
	require.NoError(t, err)
	assert.Equal(t, pol, got)

	got.Bindings[0].Members[0] = "changed"
	got, err = restored.GetSchemaPolicy(ctx, "sch")
	require.NoError(t, err)
	assert.Equal(t, pol, got, "a returned policy is a copy")
}

// TestRestoreAdoptsWireState restores a file saved while the REST handler still
// kept schemas and snapshots, one of them from before revisions had a seq.
func TestRestoreAdoptsWireState(t *testing.T) {
	ctx := context.Background()
	m, clock := newTestMock()

	expire := clock.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	require.NoError(t, m.Restore(ctx, []byte(`{"wire":{
		"schemas":{"test-project/sch":{"counter":2,"iam":{"etag":"e"},"revisions":[
			{"id":"aa","type":"AVRO","definition":"\"string\""},{"id":"bb","type":"AVRO","definition":"\"int\""}]}},
		"snapshots":{"test-project/snap":{"topic":"test-project/top","end":4,"acked":{"0":true},"expireTime":"`+expire+`"}}}}`)))

	s, err := m.GetSchema(ctx, "sch")
	require.NoError(t, err)
	assert.Equal(t, "sch", s.ID)
	assert.Equal(t, "bb", s.RevisionID)

	revs, err := m.TopicSchemas(ctx, driver.GCPSchemaSettings{Schema: "sch", FirstRevisionID: "bb"})
	require.NoError(t, err)
	assert.Len(t, revs, 1)

	snap, err := m.GetSnapshot(ctx, "snap")
	require.NoError(t, err)
	assert.Equal(t, testTopic, snap.Topic)

	left, err := m.ListTopicSnapshots(testTopic)
	require.NoError(t, err)
	assert.Empty(t, left, "the topic of the snapshot was deleted")
}
