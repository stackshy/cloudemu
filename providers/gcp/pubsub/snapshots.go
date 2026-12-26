package pubsub

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const (
	// snapshotTTL is the longest a snapshot can live after its creation.
	snapshotTTL = 7 * 24 * time.Hour
	// minSnapshotLifetime is the shortest lifetime a new snapshot may have
	// (https://cloud.google.com/pubsub/docs/replay-overview).
	minSnapshotLifetime = time.Hour
)

// snapshotRecord captures a subscription's ack cursor for later seek/replay.
// Its maps are replaced, never changed in place, because readers share them.
type snapshotRecord struct {
	Topic string `json:"topic"` // projectctx key of the snapshotted topic
	// End is the length of the topic's log when it was deleted, nil while the
	// topic exists.
	End        *int              `json:"end,omitempty"`
	Acked      map[int]bool      `json:"acked,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	CreateTime time.Time         `json:"createTime"`
	ExpireTime time.Time         `json:"expireTime"`
	IAM        *driver.GCPPolicy `json:"iam,omitempty"`
}

func (s *snapshotRecord) view(key string) *driver.GCPSnapshot {
	project, name, _ := projectctx.Split(key)
	topicProject, topic, _ := projectctx.Split(s.Topic)

	return &driver.GCPSnapshot{
		Project:    project,
		Name:       name,
		Topic:      "projects/" + topicProject + "/topics/" + topic,
		Labels:     maps.Clone(s.Labels),
		CreateTime: s.CreateTime,
		ExpireTime: s.ExpireTime,
	}
}

// at reports whether the snapshot was taken of the topic a cursor points into,
// and not of another topic of the same name.
func (s *snapshotRecord) at(c *driver.GCPCursor) bool {
	if s.Topic != topicKey(c.Topic) || (s.End == nil) != (c.End == nil) {
		return false
	}

	return s.End == nil || *s.End == *c.End
}

// topicKey is the projectctx key of a topic given by its full resource name.
func topicKey(name string) string {
	return projectctx.Key(projectctx.FromPath(name), shortName(name))
}

// sweepSnapshots removes expired snapshots.
func (m *Mock) sweepSnapshots() {
	now := m.nativeNow()

	for key := range m.snapshots.All() {
		m.snapshots.UpdateOrDelete(key, func(s snapshotRecord) (snapshotRecord, bool) {
			return s, !now.After(s.ExpireTime)
		})
	}
}

func snapshotNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "snapshot %s not found", name)
}

// CreateSnapshot captures the cursor of a subscription.
func (m *Mock) CreateSnapshot(ctx context.Context, cfg *driver.GCPSnapshotConfig) (*driver.GCPSnapshot, error) {
	sub := shortName(cfg.Subscription)
	if sub == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "invalid subscription "+strconv.Quote(cfg.Subscription)+
			": it is required, in the form projects/{project}/subscriptions/{subscription}")
	}

	if err := m.CheckLabels(cfg.Labels); err != nil {
		return nil, err
	}

	m.sweepSnapshots()

	if cfg.Cursor == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "subscription %s not found", sub)
	}

	key := m.nativeKey(ctx, cfg.Name)
	exists := cerrors.Newf(cerrors.AlreadyExists, "snapshot %s already exists", cfg.Name)

	if m.snapshots.Has(key) {
		return nil, exists
	}

	// The lifetime is 7 days minus the age of the oldest unacked message.
	lifetime := snapshotTTL - cfg.Cursor.OldestUnacked
	if lifetime < minSnapshotLifetime {
		return nil, cerrors.New(cerrors.FailedPrecondition,
			"the subscription's backlog is too old: the snapshot would expire in less than 1 hour")
	}

	now := m.nativeNow()
	rec := snapshotRecord{
		Topic:      topicKey(cfg.Cursor.Topic),
		End:        copyInt(cfg.Cursor.End),
		Acked:      maps.Clone(cfg.Cursor.Acked),
		Labels:     maps.Clone(cfg.Labels),
		CreateTime: now,
		ExpireTime: now.Add(lifetime),
	}

	if !m.snapshots.SetIfAbsent(key, rec) {
		return nil, exists
	}

	return rec.view(key), nil
}

// GetSnapshot returns a snapshot.
func (m *Mock) GetSnapshot(ctx context.Context, name string) (*driver.GCPSnapshot, error) {
	m.sweepSnapshots()

	key := m.nativeKey(ctx, name)

	rec, ok := m.snapshots.Get(key)
	if !ok {
		return nil, snapshotNotFound(name)
	}

	return rec.view(key), nil
}

// ListSnapshots returns the snapshots of the project, ordered by name.
func (m *Mock) ListSnapshots(ctx context.Context) ([]driver.GCPSnapshot, error) {
	project := m.nativeProject(ctx)

	return m.listSnapshots(func(key string, _ *snapshotRecord) bool {
		p, _, _ := projectctx.Split(key)

		return p == project
	}), nil
}

// ListTopicSnapshots returns the snapshots of an existing topic, in every
// project.
func (m *Mock) ListTopicSnapshots(topic string) ([]driver.GCPSnapshot, error) {
	want := topicKey(topic)

	return m.listSnapshots(func(_ string, s *snapshotRecord) bool {
		return s.Topic == want && s.End == nil
	}), nil
}

func (m *Mock) listSnapshots(match func(key string, s *snapshotRecord) bool) []driver.GCPSnapshot {
	m.sweepSnapshots()

	all := m.snapshots.All()

	var out []driver.GCPSnapshot

	for _, key := range slices.Sorted(maps.Keys(all)) {
		if rec := all[key]; match(key, &rec) {
			out = append(out, *rec.view(key))
		}
	}

	return out
}

// UpdateSnapshot changes the named fields, or none of them when one is invalid.
func (m *Mock) UpdateSnapshot(
	ctx context.Context, name string, update *driver.GCPSnapshotUpdate,
) (*driver.GCPSnapshot, error) {
	m.sweepSnapshots()

	key := m.nativeKey(ctx, name)

	var out *driver.GCPSnapshot

	found, err := m.snapshots.Mutate(key, func(rec *snapshotRecord) error {
		if err := m.applySnapshotUpdate(rec, update); err != nil {
			return err
		}

		out = rec.view(key)

		return nil
	})
	if !found {
		return nil, snapshotNotFound(name)
	}

	return out, err
}

// applySnapshotUpdate validates the named fields of src and merges them into
// dst. Only labels and expireTime can be updated.
func (m *Mock) applySnapshotUpdate(dst *snapshotRecord, src *driver.GCPSnapshotUpdate) error {
	for _, f := range src.Fields {
		switch f {
		case fieldLabels:
			if err := m.CheckLabels(src.Labels); err != nil {
				return err
			}

			dst.Labels = maps.Clone(src.Labels)
		case fieldExpireTime:
			t, err := time.Parse(time.RFC3339Nano, src.ExpireTime)
			if err != nil {
				return cerrors.Newf(cerrors.InvalidArgument,
					"invalid snapshot.expireTime %q: it must be an RFC 3339 timestamp", src.ExpireTime)
			}

			if latest := dst.CreateTime.Add(snapshotTTL); t.After(latest) {
				return cerrors.Newf(cerrors.InvalidArgument,
					"invalid snapshot.expireTime %q: a snapshot lives at most 7 days, until %s",
					src.ExpireTime, latest.UTC().Format(time.RFC3339Nano))
			}

			dst.ExpireTime = t.UTC()
		default:
			return cerrors.Newf(cerrors.InvalidArgument,
				"field %q of a snapshot cannot be updated: only labels and expireTime can", f)
		}
	}

	return nil
}

// DeleteSnapshot deletes a snapshot.
func (m *Mock) DeleteSnapshot(ctx context.Context, name string) error {
	if !m.snapshots.Delete(m.nativeKey(ctx, name)) {
		return snapshotNotFound(name)
	}

	return nil
}

// ResolveSeek refuses a seek that sets both members of the target union, even
// as empty strings, or none, and one to a snapshot of another topic.
func (m *Mock) ResolveSeek(ctx context.Context, seek *driver.GCPSeek) (*driver.GCPSeekTarget, error) {
	if seek.Time != nil && seek.Snapshot != nil {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"oneof field 'target' is already set: only one of time and snapshot may be specified")
	}

	if seek.Cursor == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "subscription %s not found", seek.Subscription)
	}

	switch {
	case seek.Snapshot != nil && *seek.Snapshot != "":
		acked, err := m.snapshotAcks(ctx, *seek.Snapshot, seek.Cursor)
		if err != nil {
			return nil, err
		}

		return &driver.GCPSeekTarget{Acked: acked}, nil
	case seek.Time != nil && *seek.Time != "":
		t, err := time.Parse(time.RFC3339Nano, *seek.Time)
		if err != nil {
			return nil, cerrors.New(cerrors.InvalidArgument, "invalid time: "+err.Error())
		}

		return &driver.GCPSeekTarget{Time: t}, nil
	}

	return nil, cerrors.New(cerrors.InvalidArgument, "seek requires time or snapshot")
}

// snapshotAcks returns a copy of the acked messages a snapshot captured.
func (m *Mock) snapshotAcks(ctx context.Context, snapshot string, cursor *driver.GCPCursor) (map[int]bool, error) {
	m.sweepSnapshots()

	rec, ok := m.snapshots.Get(m.nativeRefKey(ctx, snapshot))
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, "snapshot not found")
	}

	if !rec.at(cursor) {
		return nil, cerrors.New(cerrors.FailedPrecondition,
			"the snapshot's topic does not match the subscription's topic")
	}

	acked := make(map[int]bool, len(rec.Acked))
	maps.Copy(acked, rec.Acked)

	return acked, nil
}

// SnapshotsHold reports whether a snapshot of the topic has not acked message
// index.
func (m *Mock) SnapshotsHold(topic string, index int) bool {
	m.sweepSnapshots()

	return heldBySnapshot(m.topicSnapshots(topic), index)
}

func (m *Mock) topicSnapshots(topic string) map[string]snapshotRecord {
	key := topicKey(topic)

	return m.snapshots.Filter(func(_ string, s snapshotRecord) bool { return s.Topic == key })
}

// ReleaseMessages drops the acks of messages that every snapshot of the topic
// has acked, so the ack maps stay bounded. The caller prunes the same range of
// its log and allows no other change to that log meanwhile.
func (m *Mock) ReleaseMessages(topic string, from, to int) int {
	m.sweepSnapshots()

	snaps := m.topicSnapshots(topic)

	released := from
	for released < to && !heldBySnapshot(snaps, released) {
		released++
	}

	if released == from {
		return from
	}

	for name := range snaps {
		m.snapshots.Update(name, func(s snapshotRecord) snapshotRecord {
			acked := make(map[int]bool, len(s.Acked))

			for idx, v := range s.Acked {
				if idx < from || idx >= released {
					acked[idx] = v
				}
			}

			s.Acked = acked

			return s
		})
	}

	return released
}

func heldBySnapshot(snaps map[string]snapshotRecord, idx int) bool {
	for name := range snaps {
		if !snaps[name].Acked[idx] {
			return true
		}
	}

	return false
}

// EndTopicSnapshots keeps the snapshots of a deleted topic apart from those of
// a topic created again under the same name.
func (m *Mock) EndTopicSnapshots(topic string, end int) {
	for name := range m.topicSnapshots(topic) {
		m.snapshots.Update(name, func(s snapshotRecord) snapshotRecord {
			if s.End == nil {
				s.End = &end
			}

			return s
		})
	}
}

// GetSnapshotPolicy returns the IAM policy of a snapshot, nil when none was set.
func (m *Mock) GetSnapshotPolicy(ctx context.Context, name string) (*driver.GCPPolicy, error) {
	rec, ok := m.snapshots.Get(m.nativeKey(ctx, name))
	if !ok {
		return nil, snapshotNotFound(name)
	}

	return copyPolicy(rec.IAM), nil
}

// SetSnapshotPolicy replaces the IAM policy of a snapshot.
func (m *Mock) SetSnapshotPolicy(ctx context.Context, name string, policy *driver.GCPPolicy) error {
	ok := m.snapshots.Update(m.nativeKey(ctx, name), func(s snapshotRecord) snapshotRecord {
		s.IAM = copyPolicy(policy)

		return s
	})
	if !ok {
		return snapshotNotFound(name)
	}

	return nil
}

func copyInt(p *int) *int {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}

func copyPolicy(p *driver.GCPPolicy) *driver.GCPPolicy {
	if p == nil {
		return nil
	}

	out := *p
	out.Bindings = slices.Clone(p.Bindings)

	for i := range out.Bindings {
		out.Bindings[i].Members = slices.Clone(p.Bindings[i].Members)
		out.Bindings[i].Condition = slices.Clone(p.Bindings[i].Condition)
	}

	return &out
}
