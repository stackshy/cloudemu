package servicebus

import (
	"context"
	"encoding/json"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// serviceBusSnapshot is the full serialized state of the Service Bus mock: every
// message store keyed by its URL, and every namespace keyed by its name.
// namespaceState is saved as it is: its fields are exported. queueData is built almost entirely from unexported
// fields, so it is promoted to an exported snapshot form (its message elements,
// sbMessage, are already all-exported and serialize directly). The
// wired function triggers, the monitoring backend, and *config.Options are
// intentionally not captured.
type serviceBusSnapshot struct {
	Queues     map[string]*queueSnapshot  `json:"queues,omitempty"`
	Namespaces map[string]*namespaceState `json:"namespaces,omitempty"`
}

// queueSnapshot mirrors queueData, promoting its unexported attribute fields,
// message list, and dedup indexes to exported forms.
type queueSnapshot struct {
	Info                   driver.QueueInfo         `json:"info"`
	Messages               []*sbMessage             `json:"messages,omitempty"`
	DelaySeconds           int                      `json:"delaySeconds,omitempty"`
	VisibilityTimeout      int                      `json:"visibilityTimeout,omitempty"`
	MaxMessageSize         int                      `json:"maxMessageSize,omitempty"`
	MessageRetention       int                      `json:"messageRetention,omitempty"`
	CreatedAt              time.Time                `json:"createdAt"`
	LastModifiedAt         time.Time                `json:"lastModifiedAt"`
	DeduplicationIndex     map[string]time.Time     `json:"deduplicationIndex,omitempty"`
	RequiresDupDetection   bool                     `json:"requiresDupDetection,omitempty"`
	DupDetectionWindow     time.Duration            `json:"dupDetectionWindow,omitempty"`
	DedupByMessageID       map[string]time.Time     `json:"dedupByMessageId,omitempty"`
	DLQConfig              *driver.DeadLetterConfig `json:"dlqConfig,omitempty"`
	DeadLetterOnExpiration bool                     `json:"deadLetterOnExpiration,omitempty"`
	Metadata               map[string]string        `json:"metadata,omitempty"`
	RequiresSession        bool                     `json:"requiresSession,omitempty"`
	Sessions               map[string]*sessionState `json:"sessions,omitempty"`
	LastSequence           int64                    `json:"lastSequence,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Service Bus message bodies are the queue state, not bulk object assets.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := serviceBusSnapshot{
		Queues:     make(map[string]*queueSnapshot, m.queues.Len()),
		Namespaces: m.namespaces.All(),
	}

	for url, qd := range m.queues.All() {
		snap.Queues[url] = snapshotQueue(qd)
	}

	if len(snap.Queues) == 0 {
		snap.Queues = nil
	}

	return snapshot.Value(snap), nil
}

// snapshotQueue captures a store's state. The result shares the stored values,
// which no writer changes in place.
func snapshotQueue(qd *queueData) *queueSnapshot {
	r := qd.rt.Load()

	return &queueSnapshot{
		Info: qd.info, Messages: r.messages, DelaySeconds: qd.delaySeconds, VisibilityTimeout: qd.visibilityTimeout,
		MaxMessageSize: qd.maxMessageSize, MessageRetention: qd.messageRetention,
		CreatedAt: qd.createdAt, LastModifiedAt: qd.lastModifiedAt,
		DeduplicationIndex: r.deduplicationIndex, RequiresDupDetection: qd.requiresDupDetection,
		DupDetectionWindow: qd.dupDetectionWindow, DedupByMessageID: r.dedupByMessageID,
		DLQConfig: qd.dlqConfig, DeadLetterOnExpiration: qd.deadLetterOnExpiration,
		Metadata: qd.metadata, RequiresSession: qd.requiresSession, Sessions: r.sessions,
		LastSequence: r.lastSequence,
	}
}

// Restore rebuilds every queue under its original URL with its messages,
// attributes, and dedup state intact, and replaces every namespace.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap serviceBusSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return err
	}

	restored := make(map[string]*queueData, len(snap.Queues))
	for url, qs := range snap.Queues {
		restored[url] = restoreQueue(qs, memstore.WithCounter(m.writes))
		m.queues.Set(url, restored[url])
	}

	// Dead-letter links are derived, not saved, so they are rebuilt here.
	for _, qd := range restored {
		m.linkDeadLetter(qd)
	}

	m.namespaces.Clear()

	for key, ns := range snap.Namespaces {
		ns.fillMaps()
		m.namespaces.Set(key, ns)
	}

	return nil
}

func restoreQueue(qs *queueSnapshot, counted memstore.Option) *queueData {
	return &queueData{
		info: qs.Info, delaySeconds: qs.DelaySeconds, visibilityTimeout: qs.VisibilityTimeout,
		maxMessageSize: qs.MaxMessageSize, messageRetention: qs.MessageRetention,
		createdAt: qs.CreatedAt, lastModifiedAt: qs.LastModifiedAt,
		requiresDupDetection: qs.RequiresDupDetection, dupDetectionWindow: qs.DupDetectionWindow,
		dlqConfig: qs.DLQConfig, deadLetterOnExpiration: qs.DeadLetterOnExpiration,
		metadata: qs.Metadata, requiresSession: qs.RequiresSession, peekLock: qs.DLQConfig != nil,
		rt: memstore.NewCell(queueRuntime{
			messages: qs.Messages, deduplicationIndex: qs.DeduplicationIndex,
			dedupByMessageID: qs.DedupByMessageID, sessions: qs.Sessions, lastSequence: qs.LastSequence,
		}, counted),
	}
}

// fillMaps allocates the child maps a snapshot leaves out, so a restored
// namespace takes new children.
func (ns *namespaceState) fillMaps() {
	ns.Queues = orEmpty(ns.Queues)
	ns.Topics = orEmpty(ns.Topics)
	ns.AuthRules = orEmpty(ns.AuthRules)

	for _, q := range ns.Queues {
		q.AuthRules = orEmpty(q.AuthRules)
	}

	for _, t := range ns.Topics {
		t.Subs = orEmpty(t.Subs)
		t.AuthRules = orEmpty(t.AuthRules)

		for _, s := range t.Subs {
			s.Rules = orEmpty(s.Rules)
		}
	}
}

func orEmpty[V any](m map[string]V) map[string]V {
	if m == nil {
		return map[string]V{}
	}

	return m
}
