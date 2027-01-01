package pubsub

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var (
	_ driver.PubSubTopics    = (*Mock)(nil)
	_ driver.PubSubTopicLogs = (*Mock)(nil)
)

// topicState is what a topic adds to its queue. The labels are the queue's
// tags; a snapshot keeps them there. A change replaces a map, slice or pointer
// as a whole, never what it holds.
type topicState struct {
	Settings driver.PubSubTopicSettings
	IAM      *driver.PubSubIAMPolicy
}

// topicLogs holds the message logs by scope key of their topic. A log stays
// when its topic is deleted, for the subscriptions that still drain it.
type topicLogs struct {
	mu     sync.RWMutex
	lastID uint64
	logs   map[string]*topicLog
}

// topicLog is one message log. Messages is only appended to and resliced, so a
// reader may keep a slice of it without the lock.
type topicLog struct {
	Base     int                    `json:"base,omitempty"`
	Messages []driver.PubSubMessage `json:"messages,omitempty"`
}

func topicName(project, name string) string { return idgen.GCPID(project, "topics", name) }

func (m *Mock) hasTopic(project, name string) bool { return m.queues.Has(topicURL(project, name)) }

func topicURL(project, name string) string {
	return "projects/" + project + "/subscriptions/" + name
}

func (m *Mock) project(ctx context.Context) string {
	return scope.ProjectOr(ctx, m.opts.ProjectID)
}

// topic returns the queue that holds a topic of the request's project.
func (m *Mock) topic(ctx context.Context, name string) (*queueData, error) {
	qd, ok := m.queues.Get(topicURL(m.project(ctx), name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "%s not found", name)
	}

	return qd, nil
}

// CreateTopic creates a topic, which is a queue with Pub/Sub settings.
func (m *Mock) CreateTopic(ctx context.Context, name string, settings *driver.PubSubTopicSettings) (*driver.PubSubTopic, error) {
	if err := checkID("topic", name); err != nil {
		return nil, err
	}

	m.schemaUse.RLock()
	defer m.schemaUse.RUnlock()

	if err := m.checkTopicSettings(m.project(ctx), settings); err != nil {
		return nil, err
	}

	qd, err := m.createQueue(ctx, &driver.QueueConfig{Name: name, Tags: settings.Labels}, &topicState{Settings: settings.Clone()})
	if err != nil {
		return nil, err
	}

	return qd.asTopic(), nil
}

// GetTopic returns a topic.
func (m *Mock) GetTopic(ctx context.Context, name string) (*driver.PubSubTopic, error) {
	qd, err := m.topic(ctx, name)
	if err != nil {
		return nil, err
	}

	return qd.asTopic(), nil
}

// UpdateTopic applies the named fields of settings. A path that names no topic
// field is refused, and a field that cannot be updated here is ignored.
func (m *Mock) UpdateTopic(
	ctx context.Context, name string, settings *driver.PubSubTopicSettings, fields []string,
) (*driver.PubSubTopic, error) {
	qd, err := m.topic(ctx, name)
	if err != nil {
		return nil, err
	}

	fields, err = parseUpdateMask("Topic", fields)
	if err != nil {
		return nil, err
	}

	m.schemaUse.RLock()
	defer m.schemaUse.RUnlock()

	// Only the named fields are checked: a topic whose schema is gone can still
	// change its labels.
	var changed driver.PubSubTopicSettings

	applyTopicFields(&changed, settings, fields)

	if err := m.checkTopicSettings(m.project(ctx), &changed); err != nil {
		return nil, err
	}

	if err := qd.topic.Mutate(updateTopic(settings, fields)); err != nil {
		return nil, err
	}

	return qd.asTopic(), nil
}

// ListTopics returns the topics of the request's project, or of every project
// under scope.AllProjects, by project and name.
func (m *Mock) ListTopics(ctx context.Context) ([]driver.PubSubTopic, error) {
	project, every := m.project(ctx), scope.IsAllProjects(ctx)

	var out []driver.PubSubTopic

	for _, qd := range m.queues.SortedValues() {
		if t := qd.asTopic(); every || t.Project == project {
			out = append(out, *t)
		}
	}

	return out, nil
}

// DeleteTopic deletes a topic. Its message log and its subscriptions stay.
func (m *Mock) DeleteTopic(ctx context.Context, name string) error {
	if !m.deleteQueue(topicURL(m.project(ctx), name)) {
		return cerrors.Newf(cerrors.NotFound, "%s not found", name)
	}

	return nil
}

// GetTopicIAMPolicy returns the policy of a topic, an empty one when none was
// set.
func (m *Mock) GetTopicIAMPolicy(ctx context.Context, name string) (*driver.PubSubIAMPolicy, error) {
	qd, err := m.topic(ctx, name)
	if err != nil {
		return nil, cerrors.Newf(cerrors.NotFound, "topics %s not found", name)
	}

	return currentPolicy(qd.topic.Load().IAM), nil
}

// SetTopicIAMPolicy replaces the policy of a topic. The etag check and the
// write are one step, so of two writers that read the same policy one fails.
func (m *Mock) SetTopicIAMPolicy(
	ctx context.Context, name string, policy *driver.PubSubIAMPolicy,
) (*driver.PubSubIAMPolicy, error) {
	qd, err := m.topic(ctx, name)
	if err != nil {
		return nil, cerrors.Newf(cerrors.NotFound, "topics %s not found", name)
	}

	var stored *driver.PubSubIAMPolicy

	err = qd.topic.Mutate(func(t *topicState) error {
		t.IAM, err = nextPolicy(t.IAM, policy)
		stored = t.IAM.Clone()

		return err
	})

	return stored, err
}

func currentPolicy(p *driver.PubSubIAMPolicy) *driver.PubSubIAMPolicy {
	if p == nil {
		return &driver.PubSubIAMPolicy{Version: 1, Etag: resourceiamdriver.InitialEtag()}
	}

	return p.Clone()
}

// PublishMessages adds messages to a topic's log once they are within the
// publish limits and conform to the topic's schema, and delivers them.
func (m *Mock) PublishMessages(ctx context.Context, topic string, msgs []driver.PubSubMessage) (driver.PubSubTopicLog, error) {
	qd, err := m.topic(ctx, topic)
	if err != nil {
		return driver.PubSubTopicLog{}, err
	}

	if err := checkMessages(msgs); err != nil {
		return driver.PubSubTopicLog{}, err
	}

	t := qd.asTopic()
	if err := m.checkConforms(t.Project, t.Settings.SchemaSettings, msgs); err != nil {
		return driver.PubSubTopicLog{}, err
	}

	added := m.AppendMessages(t.Project, topic, withDepth(ctx, msgs))

	lifecycle.Defer(ctx, func(ctx context.Context) { m.deliverAdded(ctx, t.Project, topic, &added) })

	return added, nil
}

// PublishEvent publishes a message of another service or a dead letter,
// without the checks of a client publish, and returns it with its id.
//
//cloudemu:nointercept other services publish through it; the client publish is PublishMessages
func (m *Mock) PublishEvent(ctx context.Context, project, topic string, msg *driver.PubSubMessage) driver.PubSubMessage {
	if project == "" {
		project = m.opts.ProjectID
	}

	project = m.projectByID(project)
	added := m.AppendMessages(project, topic, withDepth(ctx, []driver.PubSubMessage{*msg}))

	lifecycle.Defer(ctx, func(ctx context.Context) { m.deliverAdded(ctx, project, topic, &added) })

	return added.Messages[0]
}

// withDepth stamps the delivery depth of ctx on the messages that have none, so
// a destination that publishes back to its own topic stops at the limit.
func withDepth(ctx context.Context, msgs []driver.PubSubMessage) []driver.PubSubMessage {
	out := slices.Clone(msgs)
	for i := range out {
		if out[i].Depth == 0 {
			out[i].Depth = recursionguard.Depth(ctx)
		}
	}

	return out
}

// PublishIncident publishes a Cloud Monitoring incident to the topic of a
// notification channel, a resource name or a bare topic id.
//
//cloudemu:nointercept Cloud Monitoring publishes through it; the client publish is PublishMessages
func (m *Mock) PublishIncident(ctx context.Context, topic string, data []byte) {
	project, name := m.resourceRef(m.opts.ProjectID, topic)

	m.PublishEvent(ctx, project, name, &driver.PubSubMessage{Data: string(data)})
}

// AppendMessages adds messages to a topic's log, stamped with an id and the
// publish time. It delivers nothing.
//
//cloudemu:nointercept a building block of both publishes; the client publish is PublishMessages
func (m *Mock) AppendMessages(project, topic string, msgs []driver.PubSubMessage) driver.PubSubTopicLog {
	added := slices.Clone(msgs)
	now := m.opts.Clock.Now().UTC()

	m.logs.mu.Lock()
	defer m.logs.mu.Unlock()

	for i := range added {
		m.logs.lastID++
		added[i].ID = strconv.FormatUint(m.logs.lastID, 10)
		added[i].PublishTime = now
		added[i].Attributes = maps.Clone(added[i].Attributes)
	}

	key := m.logKey(project, topic)

	log, ok := m.logs.logs[key]
	if !ok {
		log = &topicLog{}
		m.logs.logs[key] = log
	}

	first := log.Base + len(log.Messages)
	log.Messages = append(log.Messages, added...)

	return driver.PubSubTopicLog{Base: first, Messages: added}
}

// TopicLog returns the messages a topic holds.
//
//cloudemu:nointercept the delivery loop reads a log through it; no Pub/Sub operation
func (m *Mock) TopicLog(project, topic string) driver.PubSubTopicLog {
	key := m.logKey(project, topic)

	var out driver.PubSubTopicLog

	if project, name, _ := scope.Split(key); name != "" {
		if qd, ok := m.queues.Get(topicURL(project, name)); ok {
			out.Retention = qd.topic.Load().Settings.MessageRetentionDuration
		}
	}

	m.logs.mu.RLock()
	defer m.logs.mu.RUnlock()

	if log, ok := m.logs.logs[key]; ok {
		out.Base, out.Messages = log.Base, slices.Clip(log.Messages)
	}

	return out
}

// TrimTopicLog drops the messages below index before.
//
//cloudemu:nointercept retention drops delivered messages with it; no Pub/Sub operation
func (m *Mock) TrimTopicLog(project, topic string, before int) {
	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	m.trimLog(m.logKey(project, topic), before)
}

func (l *topicLogs) trim(key string, before int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	log, ok := l.logs[key]
	if !ok {
		return
	}

	n := min(before-log.Base, len(log.Messages))
	if n <= 0 {
		return
	}

	rest := log.Messages[n:]
	// Copying releases the dropped payloads. It is done only when most of the
	// log goes, so that dropping messages one by one stays cheap.
	if n >= len(rest) {
		rest = slices.Clone(rest)
	}

	log.Base, log.Messages = log.Base+n, rest
}

func (m *Mock) logKey(project, topic string) string {
	if project == "" {
		project = m.opts.ProjectID
	}

	return scope.Key(project, topic)
}

func (m *Mock) checkTopicSettings(project string, s *driver.PubSubTopicSettings) error {
	if err := checkLabels(s.Labels); err != nil {
		return err
	}

	if err := checkRetention(s.MessageRetentionDuration); err != nil {
		return err
	}

	return m.checkSchemaSettings(project, s.SchemaSettings)
}

func applyTopicFields(dst, src *driver.PubSubTopicSettings, fields []string) {
	for _, f := range fields {
		switch f {
		case driver.PubSubTopicLabels:
			dst.Labels = src.Labels
		case driver.PubSubTopicMessageRetention:
			dst.MessageRetentionDuration = src.MessageRetentionDuration
		case driver.PubSubTopicSchemaSettings:
			dst.SchemaSettings = src.SchemaSettings
		case driver.PubSubTopicKMSKeyName:
			dst.KMSKeyName = src.KMSKeyName
		case driver.PubSubTopicMessageStoragePolicy:
			dst.MessageStoragePolicy = src.MessageStoragePolicy
		}
	}
}

// asTopic is a copy of the topic the queue holds.
func (qd *queueData) asTopic() *driver.PubSubTopic {
	return &driver.PubSubTopic{
		Project: scope.FromPath(qd.info.URL), Name: qd.info.Name, Settings: qd.topic.Load().Settings.Clone(),
	}
}

// updateTopic is the edit that applies the named fields of settings.
func updateTopic(settings *driver.PubSubTopicSettings, fields []string) func(*topicState) error {
	return func(t *topicState) error {
		next := t.Settings
		applyTopicFields(&next, settings, fields)
		t.Settings = next.Clone()

		return nil
	}
}

// nextPolicy is the policy that replaces old, provided its etag still matches.
func nextPolicy(old, policy *driver.PubSubIAMPolicy) (*driver.PubSubIAMPolicy, error) {
	current := currentPolicy(old).Etag
	if policy.Etag != "" && policy.Etag != current {
		return nil, cerrors.NewReason(cerrors.Aborted, driver.PubSubEtagMismatch,
			"there were concurrent policy changes; please retry the whole read-modify-write with the new etag")
	}

	next := policy.Clone()
	if next.Version == 0 {
		next.Version = 1
	}

	next.Etag = resourceiamdriver.NextEtag(current)

	return next, nil
}

// forgetSchema is the edit that points a topic of project at the deleted schema
// marker when it uses the schema with that store key.
func (m *Mock) forgetSchema(project, key string) func(*topicState) error {
	return func(t *topicState) error {
		s := t.Settings.SchemaSettings
		if s == nil || s.Schema == "" || m.schemaKey(project, s.Schema) != key {
			return nil
		}

		next := *s
		next.Schema = deletedSchemaName
		t.Settings.SchemaSettings = &next

		return nil
	}
}

// shortName returns the last segment of a resource name.
func shortName(full string) string {
	return full[strings.LastIndex(full, "/")+1:]
}
