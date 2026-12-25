package pubsub

import (
	"context"
	"encoding/json"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// pubsubSnapshot is the full serialized state of the Pub/Sub mock: every
// topic+subscription queue keyed by its URL, plus the attached handler's
// native wire state. queueData is built from unexported
// fields, so it is promoted to an exported snapshot form (its message elements,
// pubsubMessage, are already all-exported and serialize directly). The mutexes,
// the wired function triggers, the monitoring backend, and *config.Options are
// intentionally not captured.
type pubsubSnapshot struct {
	Queues map[string]*queueSnapshot `json:"queues,omitempty"`
	Wire   json.RawMessage           `json:"wire,omitempty"`
}

// queueSnapshot mirrors queueData, promoting its unexported attribute fields,
// message list, and dedup index to exported forms.
type queueSnapshot struct {
	Info               driver.QueueInfo         `json:"info"`
	Messages           []*pubsubMessage         `json:"messages,omitempty"`
	DelaySeconds       int                      `json:"delaySeconds,omitempty"`
	VisibilityTimeout  int                      `json:"visibilityTimeout,omitempty"`
	MaxMessageSize     int                      `json:"maxMessageSize,omitempty"`
	MessageRetention   int                      `json:"messageRetention,omitempty"`
	CreatedAt          time.Time                `json:"createdAt"`
	LastModifiedAt     time.Time                `json:"lastModifiedAt"`
	DeduplicationIndex map[string]time.Time     `json:"deduplicationIndex,omitempty"`
	DLQConfig          *driver.DeadLetterConfig `json:"dlqConfig,omitempty"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Pub/Sub message bodies are the queue state, not bulk object assets.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := pubsubSnapshot{Queues: make(map[string]*queueSnapshot, m.queues.Len())}

	for url, qd := range m.queues.All() {
		snap.Queues[url] = snapshotQueue(qd)
	}

	if len(snap.Queues) == 0 {
		snap.Queues = nil
	}

	m.mu.RLock()
	ws := m.wire
	m.mu.RUnlock()

	if ws != nil {
		wire, err := ws.ExportWire()
		if err != nil {
			return nil, err
		}

		snap.Wire = wire
	}

	return snapshot.Encoded(snap)
}

func snapshotQueue(qd *queueData) *queueSnapshot {
	qd.mu.Lock()
	defer qd.mu.Unlock()

	qs := &queueSnapshot{
		Info: qd.info, DelaySeconds: qd.delaySeconds, VisibilityTimeout: qd.visibilityTimeout,
		MaxMessageSize: qd.maxMessageSize, MessageRetention: qd.messageRetention,
		CreatedAt: qd.createdAt, LastModifiedAt: qd.lastModifiedAt,
		DeduplicationIndex: qd.deduplicationIndex, DLQConfig: qd.dlqConfig,
	}

	if len(qd.messages) > 0 {
		qs.Messages = make([]*pubsubMessage, len(qd.messages))
		copy(qs.Messages, qd.messages)
	}

	return qs
}

// Restore rebuilds every queue under its original URL with its messages,
// attributes, and dedup state intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap pubsubSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return err
	}

	for url, qs := range snap.Queues {
		m.queues.Set(url, restoreQueue(qs))
	}

	if len(snap.Wire) == 0 {
		return nil
	}

	m.mu.Lock()
	ws := m.wire

	if ws == nil {
		m.pendingWire = snap.Wire
	}
	m.mu.Unlock()

	if ws == nil {
		return nil
	}

	return ws.ImportWire(snap.Wire)
}

func restoreQueue(qs *queueSnapshot) *queueData {
	qd := &queueData{
		info: qs.Info, delaySeconds: qs.DelaySeconds, visibilityTimeout: qs.VisibilityTimeout,
		maxMessageSize: qs.MaxMessageSize, messageRetention: qs.MessageRetention,
		createdAt: qs.CreatedAt, lastModifiedAt: qs.LastModifiedAt,
		deduplicationIndex: qs.DeduplicationIndex, dlqConfig: qs.DLQConfig,
	}

	if qd.deduplicationIndex == nil {
		qd.deduplicationIndex = make(map[string]time.Time)
	}

	if len(qs.Messages) > 0 {
		qd.messages = make([]*pubsubMessage, len(qs.Messages))
		copy(qd.messages, qs.Messages)
	}

	return qd
}
