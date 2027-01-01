package driver

import (
	"context"
	"time"
)

// PubSubSnapshot is a GCP Pub/Sub snapshot: what a subscription had
// acknowledged when it was taken. Topic is the topic's full name.
type PubSubSnapshot struct {
	Project    string
	Name       string
	Topic      string
	Labels     map[string]string
	ExpireTime time.Time
}

// PubSubSeekTarget is where subscriptions.seek moves a subscription to. At most
// one field may be set, even to an empty string.
type PubSubSeekTarget struct {
	// Time is an RFC 3339 timestamp.
	Time     *string
	Snapshot *string
}

// PubSubSnapshots is the GCP Pub/Sub snapshot and seek surface. Names are
// looked up in the request's project; the subscription and the snapshot a call
// refers to may be full names in another one. An expired snapshot is gone.
type PubSubSnapshots interface {
	// CreateSnapshot keeps the backlog of a subscription for 7 days less the age
	// of its oldest message.
	CreateSnapshot(ctx context.Context, name, subscription string, labels map[string]string) (*PubSubSnapshot, error)
	GetSnapshot(ctx context.Context, name string) (*PubSubSnapshot, error)
	// UpdateSnapshot applies the named fields of snap (labels and expireTime).
	UpdateSnapshot(ctx context.Context, name string, snap *PubSubSnapshot, fields []string) (*PubSubSnapshot, error)
	ListSnapshots(ctx context.Context) ([]PubSubSnapshot, error)
	// ListTopicSnapshots lists the snapshots of a topic, which may be in other
	// projects.
	ListTopicSnapshots(ctx context.Context, topic string) ([]PubSubSnapshot, error)
	DeleteSnapshot(ctx context.Context, name string) error
	GetSnapshotIAMPolicy(ctx context.Context, name string) (*PubSubIAMPolicy, error)
	// SetSnapshotIAMPolicy replaces the policy under the etag rule of
	// SetTopicIAMPolicy.
	SetSnapshotIAMPolicy(ctx context.Context, name string, policy *PubSubIAMPolicy) (*PubSubIAMPolicy, error)

	// Seek moves a subscription to the snapshot or the time the target names.
	Seek(ctx context.Context, subscription string, target PubSubSeekTarget) error
	// SeekToSnapshot returns a subscription to the backlog a snapshot of its
	// topic kept.
	SeekToSnapshot(ctx context.Context, subscription, snapshot string) error
	// SeekToTime acknowledges what was published before t, and returns the
	// retained messages published since to the backlog.
	SeekToTime(ctx context.Context, subscription string, t time.Time) error

	// PruneTopicLog drops the messages at the head of a topic's log that no
	// subscription, snapshot or topic retention needs any more.
	PruneTopicLog(project, topic string)
}

// PubSubCursor is what a subscription has acknowledged of its topic's log.
type PubSubCursor struct {
	TopicProject string
	Topic        string
	Acked        map[int]bool
	// OldestUnacked is the age of the oldest message in the backlog.
	OldestUnacked time.Duration
}

// PubSubCursors reads and moves the cursors of subscriptions directly.
type PubSubCursors interface {
	SubscriptionCursor(project, name string) (*PubSubCursor, error)
	// SeekSubscription replaces what the subscription has acknowledged.
	SeekSubscription(project, name string, acked map[int]bool) error
	// SeekSubscriptionToTime acknowledges what was published before t, and
	// returns the retained messages published since to the backlog.
	SeekSubscriptionToTime(project, name string, t time.Time) error
	// SubscriptionTopic is the topic whose log the subscription reads, also
	// after the topic is deleted.
	SubscriptionTopic(project, name string) (topicProject, topic string, ok bool)
	// NeededFrom is the first index of a topic's log that a subscription, a
	// snapshot or the topic's retention still needs.
	NeededFrom(project, topic string) int
}
