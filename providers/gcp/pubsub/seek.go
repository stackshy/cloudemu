package pubsub

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var (
	_ driver.PubSubCursors   = (*Mock)(nil)
	_ driver.PubSubSnapshots = (*Mock)(nil)
)

// The lifetime of a snapshot is maxSnapshotLifetime less the age of the oldest
// unacknowledged message. One that would live less than minSnapshotLifetime is
// refused (https://cloud.google.com/pubsub/docs/replay-overview).
const (
	maxSnapshotLifetime = 7 * 24 * time.Hour
	minSnapshotLifetime = time.Hour
)

// snapshotState is what a subscription had acknowledged of a topic's log. The
// labels and the policy are replaced as a whole, never written to.
type snapshotState struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	// LogKey is the scope key of the topic.
	LogKey string `json:"logKey"`
	// End is the length of the topic's log when it was deleted, nil while the
	// topic exists.
	End        *int                    `json:"end,omitempty"`
	Acked      map[int]bool            `json:"acked,omitempty"`
	Labels     map[string]string       `json:"labels,omitempty"`
	CreateTime time.Time               `json:"createTime,omitempty"`
	ExpireTime time.Time               `json:"expireTime"`
	IAM        *driver.PubSubIAMPolicy `json:"iam,omitempty"`
}

func copyInt(p *int) *int {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}

func (s *snapshotState) sameTopic(sub *subscriptionState) bool {
	if s.LogKey != sub.LogKey || (s.End == nil) != (sub.End == nil) {
		return false
	}

	return s.End == nil || *s.End == *sub.End
}

func snapshotName(project, name string) string {
	return "projects/" + project + "/snapshots/" + name
}

func snapshotNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "snapshot %s not found", name)
}

func (s *snapshotState) view() *driver.PubSubSnapshot {
	topicProject, topic, _ := scope.Split(s.LogKey)

	return &driver.PubSubSnapshot{
		Project: s.Project, Name: s.Name, Topic: topicName(topicProject, topic), Labels: maps.Clone(s.Labels), ExpireTime: s.ExpireTime,
	}
}

// firstKept is the first index of a topic's log a snapshot holds, or the end of
// the log. The caller holds s.mu.
func (s *subscriptions) firstKept(logKey string, log topicView, now time.Time) int {
	s.dropExpired(now)

	end := log.end()

	for _, snap := range s.snapshots {
		if snap.LogKey != logKey {
			continue
		}

		for idx := log.Base; idx < end; idx++ {
			if !snap.Acked[idx] {
				end = idx
			}
		}
	}

	return end
}

// dropExpired removes the expired snapshots. The caller holds s.mu.
func (s *subscriptions) dropExpired(now time.Time) {
	maps.DeleteFunc(s.snapshots, func(_ string, snap *snapshotState) bool { return now.After(snap.ExpireTime) })
}

// withSnapshot runs fn on a snapshot of the request's project under the lock.
func (m *Mock) withSnapshot(ctx context.Context, name string, fn func(*snapshotState) error) error {
	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	m.subs.dropExpired(m.now())

	snap, ok := m.subs.snapshots[scope.Key(m.project(ctx), name)]
	if !ok {
		return snapshotNotFound(name)
	}

	return fn(snap)
}

// CreateSnapshot keeps what a subscription has acknowledged so far.
func (m *Mock) CreateSnapshot(ctx context.Context, name, subscription string, labels map[string]string) (*driver.PubSubSnapshot, error) {
	if shortName(subscription) == "" {
		return nil, invalidArg("invalid subscription %q: it is required, in the form projects/{project}/subscriptions/{subscription}",
			subscription)
	}

	if err := checkID("snapshot", name); err != nil {
		return nil, err
	}

	if err := checkLabels(labels); err != nil {
		return nil, err
	}

	project := m.project(ctx)
	key, now := scope.Key(project, name), m.now()

	var out *driver.PubSubSnapshot

	err := m.subs.with(scope.Key(resourceRef(project, subscription)), func(s *subscriptionState) error {
		m.subs.dropExpired(now)

		if _, exists := m.subs.snapshots[key]; exists {
			return cerrors.Newf(cerrors.AlreadyExists, "snapshot %s already exists", name)
		}

		lifetime := maxSnapshotLifetime - m.oldestUnacked(s)
		if lifetime < minSnapshotLifetime {
			return cerrors.New(cerrors.FailedPrecondition,
				"the subscription's backlog is too old: the snapshot would expire in less than 1 hour")
		}

		snap := &snapshotState{
			Project: project, Name: name, LogKey: s.LogKey, End: copyInt(s.End),
			Acked: maps.Clone(s.Acked), Labels: maps.Clone(labels),
			CreateTime: now, ExpireTime: now.Add(lifetime),
		}
		m.subs.snapshots[key], out = snap, snap.view()

		return nil
	})

	return out, err
}

// GetSnapshot returns a snapshot.
func (m *Mock) GetSnapshot(ctx context.Context, name string) (*driver.PubSubSnapshot, error) {
	var out *driver.PubSubSnapshot

	err := m.withSnapshot(ctx, name, func(s *snapshotState) error {
		out = s.view()

		return nil
	})

	return out, err
}

// UpdateSnapshot updates a snapshot's labels and expireTime.
func (m *Mock) UpdateSnapshot(
	ctx context.Context, name string, snap *driver.PubSubSnapshot, fields []string,
) (*driver.PubSubSnapshot, error) {
	fields, err := parseUpdateMask("Snapshot", fields)
	if err != nil {
		return nil, err
	}

	var out *driver.PubSubSnapshot

	err = m.withSnapshot(ctx, name, func(s *snapshotState) error {
		labels := s.Labels
		expireTime := s.ExpireTime

		for _, f := range fields {
			switch f {
			case maskFieldLabels:
				if lerr := checkLabels(snap.Labels); lerr != nil {
					return lerr
				}

				labels = maps.Clone(snap.Labels)
			case maskFieldExpireTime:
				if snap.ExpireTime.IsZero() {
					return invalidArg("invalid snapshot.expireTime: it must be an RFC 3339 timestamp")
				}

				base := s.CreateTime
				if base.IsZero() {
					base = s.ExpireTime
				}

				if latest := base.Add(maxSnapshotLifetime); snap.ExpireTime.After(latest) {
					return invalidArg("invalid snapshot.expireTime %q: a snapshot lives at most 7 days, until %s",
						snap.ExpireTime.UTC().Format(time.RFC3339Nano), latest.UTC().Format(time.RFC3339Nano))
				}

				expireTime = snap.ExpireTime.UTC()
			default:
				return invalidArg("field %q of a snapshot cannot be updated: only labels and expireTime can", f)
			}
		}

		s.Labels, s.ExpireTime = labels, expireTime
		out = s.view()

		return nil
	})

	return out, err
}

// ListSnapshots returns the snapshots of the request's project, or of every
// project under scope.AllProjects, by project and name.
func (m *Mock) ListSnapshots(ctx context.Context) ([]driver.PubSubSnapshot, error) {
	project, every := m.project(ctx), scope.IsAllProjects(ctx)

	return m.listSnapshots(func(s *snapshotState) bool { return every || s.Project == project }), nil
}

// ListTopicSnapshots returns the snapshots of a topic of the request's project,
// by project and name.
func (m *Mock) ListTopicSnapshots(ctx context.Context, topic string) ([]driver.PubSubSnapshot, error) {
	project := m.project(ctx)
	if !m.hasTopic(project, topic) {
		return nil, cerrors.Newf(cerrors.NotFound, "%s not found", topic)
	}

	key := scope.Key(project, topic)

	return m.listSnapshots(func(s *snapshotState) bool { return s.LogKey == key && s.End == nil }), nil
}

func (m *Mock) listSnapshots(match func(*snapshotState) bool) []driver.PubSubSnapshot {
	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	m.subs.dropExpired(m.now())

	var out []driver.PubSubSnapshot

	for _, s := range m.subs.snapshots {
		if match(s) {
			out = append(out, *s.view())
		}
	}

	slices.SortFunc(out, func(a, b driver.PubSubSnapshot) int {
		return strings.Compare(snapshotName(a.Project, a.Name), snapshotName(b.Project, b.Name))
	})

	return out
}

// DeleteSnapshot deletes a snapshot.
func (m *Mock) DeleteSnapshot(ctx context.Context, name string) error {
	return m.withSnapshot(ctx, name, func(s *snapshotState) error {
		delete(m.subs.snapshots, scope.Key(s.Project, s.Name))

		return nil
	})
}

// GetSnapshotIAMPolicy returns the policy of a snapshot, an empty one when none
// was set.
func (m *Mock) GetSnapshotIAMPolicy(ctx context.Context, name string) (*driver.PubSubIAMPolicy, error) {
	var out *driver.PubSubIAMPolicy

	err := m.withSnapshot(ctx, name, func(s *snapshotState) error {
		out = currentPolicy(s.IAM)

		return nil
	})

	return out, err
}

// SetSnapshotIAMPolicy replaces the policy of a snapshot, under the etag rule of
// SetTopicIAMPolicy.
func (m *Mock) SetSnapshotIAMPolicy(
	ctx context.Context, name string, policy *driver.PubSubIAMPolicy,
) (*driver.PubSubIAMPolicy, error) {
	var out *driver.PubSubIAMPolicy

	err := m.withSnapshot(ctx, name, func(s *snapshotState) error {
		next, err := nextPolicy(s.IAM, policy)
		if err != nil {
			return err
		}

		s.IAM, out = next, next.Clone()

		return nil
	})

	return out, err
}

// Seek moves a subscription to the snapshot or the time the target names.
func (m *Mock) Seek(ctx context.Context, subscription string, target driver.PubSubSeekTarget) error {
	switch {
	case target.Snapshot != nil && target.Time != nil:
		return invalidArg("only one of time and snapshot may be set")
	case target.Snapshot != nil && *target.Snapshot != "":
		return m.SeekToSnapshot(ctx, subscription, *target.Snapshot)
	case target.Time != nil && *target.Time != "":
		t, err := time.Parse(time.RFC3339Nano, *target.Time)
		if err != nil {
			return invalidArg("invalid time: %v", err)
		}

		return m.SeekToTime(ctx, subscription, t)
	default:
		return invalidArg("seek requires time or snapshot")
	}
}

// SeekToSnapshot returns a subscription to the backlog a snapshot kept. Both
// must have the same topic.
func (m *Mock) SeekToSnapshot(ctx context.Context, subscription, snapshot string) error {
	key := scope.Key(resourceRef(m.project(ctx), snapshot))

	return m.subs.with(m.subscriptionKey(ctx, subscription), func(s *subscriptionState) error {
		m.subs.dropExpired(m.now())

		snap, ok := m.subs.snapshots[key]
		if !ok {
			return cerrors.New(cerrors.NotFound, "snapshot not found")
		}

		if !snap.sameTopic(s) {
			return cerrors.New(cerrors.FailedPrecondition, "the snapshot's topic does not match the subscription's topic")
		}

		s.seek(snap.Acked)

		return nil
	})
}

// SeekToTime acknowledges what was published before t and returns the retained
// messages published since to the backlog.
func (m *Mock) SeekToTime(ctx context.Context, subscription string, t time.Time) error {
	return m.SeekSubscriptionToTime(m.project(ctx), subscription, t)
}

// SubscriptionCursor is a copy of what a subscription has acknowledged.
//
//cloudemu:nointercept reads a cursor; no Pub/Sub operation
func (m *Mock) SubscriptionCursor(project, name string) (*driver.PubSubCursor, error) {
	var out *driver.PubSubCursor

	err := m.subs.with(m.logKey(project, name), func(s *subscriptionState) error {
		topicProject, topic, _ := scope.Split(s.LogKey)
		out = &driver.PubSubCursor{
			TopicProject: topicProject, Topic: topic, Acked: maps.Clone(s.Acked), OldestUnacked: m.oldestUnacked(s),
		}

		return nil
	})

	return out, err
}

func (m *Mock) oldestUnacked(s *subscriptionState) time.Duration {
	log, now := m.topicLog(s.LogKey), m.now()

	for idx := log.Base; idx < min(log.end(), s.endOr()); idx++ {
		if age := now.Sub(log.at(idx).PublishTime); !s.Acked[idx] && s.holds(log, age) {
			return age
		}
	}

	return 0
}

// SeekSubscription replaces what a subscription has acknowledged.
//
//cloudemu:nointercept moves a cursor; the Pub/Sub operation is SeekToSnapshot
func (m *Mock) SeekSubscription(project, name string, acked map[int]bool) error {
	return m.subs.with(m.logKey(project, name), func(s *subscriptionState) error {
		s.seek(acked)

		return nil
	})
}

// SeekSubscriptionToTime acknowledges what was published before t and returns
// the retained messages published since to the backlog. An acknowledged message
// that was not retained stays acknowledged.
//
//cloudemu:nointercept moves a cursor; the Pub/Sub operation is SeekToTime
func (m *Mock) SeekSubscriptionToTime(project, name string, t time.Time) error {
	return m.subs.with(m.logKey(project, name), func(s *subscriptionState) error {
		log, now := m.topicLog(s.LogKey), m.now()

		for idx := log.Base; idx < log.end(); idx++ {
			published := log.at(idx).PublishTime

			switch {
			case published.Before(t):
				s.Acked[idx] = true
			case s.replayable(log, idx, now.Sub(published)):
				delete(s.Acked, idx)
			}
		}

		s.restart()

		return nil
	})
}

func (s *subscriptionState) seek(acked map[int]bool) {
	s.Acked = orEmpty(maps.Clone(acked))
	s.restart()
}

// restart drops the leases and the delivery counts, as a seek does.
func (s *subscriptionState) restart() {
	s.Outstanding, s.NotBefore, s.DeliveryAttempts = map[string]*lease{}, map[int]time.Time{}, map[int]int{}
}
