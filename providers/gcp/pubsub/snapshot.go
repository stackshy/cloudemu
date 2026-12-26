package pubsub

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// pubsubSnapshot is the full serialized state of the Pub/Sub mock: every
// topic+subscription queue keyed by its URL, the message logs and the schemas,
// plus the attached handler's native wire state. queueData is built from unexported
// fields, so it is promoted to an exported snapshot form (its message elements,
// pubsubMessage, are already all-exported and serialize directly). The mutexes,
// the wired function triggers, the monitoring backend, and *config.Options are
// intentionally not captured.
type pubsubSnapshot struct {
	Queues        map[string]*queueSnapshot `json:"queues,omitempty"`
	TopicLogs     map[string]topicLog       `json:"topicLogs,omitempty"`
	LastMessageID uint64                    `json:"lastMessageId,omitempty"`
	Schemas       map[string]*schemaState   `json:"schemas,omitempty"`
	Wire          json.RawMessage           `json:"wire,omitempty"`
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
	Topic              topicState               `json:"topic,omitzero"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// Pub/Sub message bodies are the queue state, not bulk object assets.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	var snap pubsubSnapshot

	m.mu.RLock()
	ws := m.wire
	m.mu.RUnlock()

	// The subscriptions go first: a message published meanwhile is then in the
	// log and not yet acknowledged, and never the other way around.
	if ws != nil {
		wire, err := ws.ExportWire()
		if err != nil {
			return nil, err
		}

		snap.Wire = wire
	}

	snap.Queues = make(map[string]*queueSnapshot, m.queues.Len())
	for url, qd := range m.queues.All() {
		snap.Queues[url] = snapshotQueue(qd)
	}

	snap.Schemas = m.schemas.All()
	snap.TopicLogs, snap.LastMessageID = m.logs.copy()

	return snapshot.Encoded(snap)
}

// copy returns the logs as they are now. Their messages never change, so they
// are shared.
func (l *topicLogs) copy() (logs map[string]topicLog, lastID uint64) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	logs = make(map[string]topicLog, len(l.logs))
	for key, log := range l.logs {
		logs[key] = topicLog{Base: log.Base, Messages: slices.Clip(log.Messages)}
	}

	return logs, l.lastID
}

func (l *topicLogs) replace(logs map[string]topicLog, lastID uint64) {
	next := make(map[string]*topicLog, len(logs))
	for key, log := range logs {
		next[key] = &log
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.logs, l.lastID = next, lastID
}

func snapshotQueue(qd *queueData) *queueSnapshot {
	qd.mu.Lock()
	defer qd.mu.Unlock()

	topic := qd.topic.Load()
	info := qd.info
	info.Tags, topic.Settings.Labels = topic.Settings.Labels, nil

	qs := &queueSnapshot{
		Info: info, DelaySeconds: qd.delaySeconds, VisibilityTimeout: qd.visibilityTimeout,
		MaxMessageSize: qd.maxMessageSize, MessageRetention: qd.messageRetention,
		CreatedAt: qd.createdAt, LastModifiedAt: qd.lastModifiedAt,
		DeduplicationIndex: qd.deduplicationIndex, DLQConfig: qd.dlqConfig, Topic: topic,
	}

	if len(qd.messages) > 0 {
		qs.Messages = make([]*pubsubMessage, len(qd.messages))
		copy(qs.Messages, qd.messages)
	}

	return qs
}

// Restore rebuilds every queue under its original URL with its messages,
// attributes, and dedup state intact, and replaces the message logs and
// schemas.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap pubsubSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return err
	}

	for url, qs := range snap.Queues {
		m.queues.Set(url, restoreQueue(qs))
	}

	m.logs.replace(snap.TopicLogs, snap.LastMessageID)
	m.schemas.Clear()

	for key, st := range snap.Schemas {
		if len(st.Revisions) > 0 {
			m.schemas.Set(key, st)
		}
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
	info, topic := qs.Info, qs.Topic
	info.Tags, topic.Settings.Labels = nil, info.Tags

	qd := &queueData{
		info: info, delaySeconds: qs.DelaySeconds, visibilityTimeout: qs.VisibilityTimeout,
		maxMessageSize: qs.MaxMessageSize, messageRetention: qs.MessageRetention,
		createdAt: qs.CreatedAt, lastModifiedAt: qs.LastModifiedAt,
		deduplicationIndex: qs.DeduplicationIndex, dlqConfig: qs.DLQConfig, topic: memstore.NewCell(topic),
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
