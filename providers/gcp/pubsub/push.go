package pubsub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/outbound"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ driver.PubSubDeliveries = (*Mock)(nil)

const (
	pushWorkers = 4
	// pushTimeout bounds one request to a push endpoint.
	pushTimeout = 10 * time.Second
)

// Values of the response_class label of subscription/push_request_count
// (https://cloud.google.com/monitoring/api/metrics_gcp_p_z#gcp-pubsub).
const (
	pushAcked       = "ack"
	pushUnreachable = "unreachable"
	pushLate        = "deadline_exceeded"
	pushRefused4xx  = "remote_server_4xx"
	pushFailed5xx   = "remote_server_5xx"
	pushInvalid     = "invalid"
	// pushDropped is a message the full queue did not take.
	pushDropped = "internal"
)

// deliveries is the background work of Pub/Sub: requests to push endpoints and
// messages for Eventarc triggers. A publish only queues them. A reset, a
// restore and a close cancel what is on its way.
type deliveries struct {
	pool   *lifecycle.Pool
	client outbound.Client

	mu        sync.Mutex
	triggers  triggerDeliverer
	functions functionInvoker
	// lines holds the pushes that wait for an earlier message with the same
	// ordering key. A key is present while a worker serves its line. waiting
	// counts the pushes of all lines.
	lines   map[string][]pushJob
	waiting int
	// retryAt is when the armed trigger retry fires, zero when none is.
	retryAt time.Time
}

// pushJob is one message on its way to a push endpoint. line is empty when the
// message has no order to keep.
type pushJob struct {
	lease driver.PubSubTriggerLease
	line  string
}

func newDeliveries(o *config.Options) deliveries {
	return deliveries{
		pool:   lifecycle.NewPool(o, "pubsub-push", pushWorkers, lifecycle.DefaultQueue),
		client: outbound.New(pushTimeout),
		lines:  map[string][]pushJob{},
	}
}

func (d *deliveries) receivers() (triggers triggerDeliverer, functions functionInvoker) {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.triggers, d.functions
}

func (d *deliveries) closed() bool { return d.pool.Context().Err() != nil }

// wait puts a job in its line. It reports first when no worker serves the line
// yet and the caller has to queue the job, and refused when too many wait.
func (d *deliveries) wait(j pushJob) (first, refused bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	line, served := d.lines[j.line]

	switch {
	case !served:
		d.lines[j.line] = nil

		return true, false
	case d.waiting >= lifecycle.DefaultQueue:
		return false, true
	}

	d.lines[j.line] = append(line, j)
	d.waiting++

	return false, false
}

// next takes the next job of a line. The line ends when none is left.
func (d *deliveries) next(name string) (pushJob, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	line := d.lines[name]
	if len(line) == 0 {
		delete(d.lines, name)

		return pushJob{}, false
	}

	d.lines[name] = line[1:]
	d.waiting--

	return line[0], true
}

// armRetry reports whether a retry has to be armed for at: not when one fires
// earlier anyway.
func (d *deliveries) armRetry(at time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.retryAt.IsZero() && !d.retryAt.After(at) {
		return false
	}

	d.retryAt = at

	return true
}

func (d *deliveries) retryFired(at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.retryAt.Equal(at) {
		d.retryAt = time.Time{}
	}
}

// dropDeliveries cancels the deliveries on their way and drops the queued ones.
// Their messages are due again.
func (m *Mock) dropDeliveries() {
	m.deliveries.pool.Reset()

	m.deliveries.mu.Lock()
	m.deliveries.lines, m.deliveries.waiting, m.deliveries.retryAt = map[string][]pushJob{}, 0, time.Time{}
	m.deliveries.mu.Unlock()

	m.ReleaseTriggerLeases()
}

// functionInvoker is Cloud Functions. A failing function does not
// fail the publish.
type functionInvoker = interface {
	InvokeForTopic(ctx context.Context, project, topic string, event []byte)
}

// SetFunctionInvoker wires Cloud Functions, so a publish invokes every function
// whose event trigger names the topic.
func (m *Mock) SetFunctionInvoker(f functionInvoker) {
	m.deliveries.mu.Lock()
	defer m.deliveries.mu.Unlock()

	m.deliveries.functions = f
}

// pushedMessage is the JSON of a message in a push request, a trigger event
// and a function event.
type pushedMessage struct {
	Data        string            `json:"data"` // base64
	Attributes  map[string]string `json:"attributes,omitempty"`
	OrderingKey string            `json:"orderingKey,omitempty"`
	MessageID   string            `json:"messageId,omitempty"`
	PublishTime string            `json:"publishTime,omitempty"`
}

// pushEnvelope is the body of a push request.
type pushEnvelope struct {
	Message      pushRequestMessage `json:"message"`
	Subscription string             `json:"subscription"`
}

// pushRequestMessage is the message of a push request. Google sends the id and
// the publish time in both spellings:
// https://cloud.google.com/pubsub/docs/push#receive_push
type pushRequestMessage struct {
	pushedMessage
	MessageIDSnake   string `json:"message_id,omitempty"`
	PublishTimeSnake string `json:"publish_time,omitempty"`
}

func newPushEnvelope(msg *driver.PubSubMessage, subscription string) pushEnvelope {
	m := newPushedMessage(msg)

	return pushEnvelope{
		Message:      pushRequestMessage{pushedMessage: m, MessageIDSnake: m.MessageID, PublishTimeSnake: m.PublishTime},
		Subscription: subscription,
	}
}

func newPushedMessage(msg *driver.PubSubMessage) pushedMessage {
	return pushedMessage{
		Data:        base64.StdEncoding.EncodeToString([]byte(msg.Data)),
		Attributes:  msg.Attributes,
		OrderingKey: msg.OrderingKey,
		MessageID:   msg.ID,
		PublishTime: msg.PublishTime.Format(time.RFC3339Nano),
	}
}

// deliverAdded delivers messages just added to a topic's log to the topic's
// push subscriptions, triggers and functions. The caller holds no lock.
func (m *Mock) deliverAdded(ctx context.Context, project, topic string, added *driver.PubSubTopicLog) {
	key := m.logKey(project, topic)

	jobs := m.leasePushes(key, added.Base, added.Base+len(added.Messages))
	triggers := m.pushTargets(func(s *subscriptionState) bool {
		return s.Trigger != "" && s.LogKey == key && s.open()
	})

	m.PruneTopicLog(project, topic)

	for _, j := range jobs {
		m.queuePush(ctx, j)
	}

	m.queueTriggers(ctx, triggers, m.now(), lifecycle.DefaultQueue)

	_, functions := m.deliveries.receivers()
	if functions == nil {
		return
	}

	for i := range added.Messages {
		if event, err := json.Marshal(newPushedMessage(&added.Messages[i])); err == nil {
			functions.InvokeForTopic(ctx, project, topic, event)
		}
	}
}

// leasePushes leases the messages first to end of a topic's log for each of its
// push subscriptions. A leased message is not pulled as well.
func (m *Mock) leasePushes(topicKey string, first, end int) []pushJob {
	if m.deliveries.closed() {
		return nil
	}

	now := m.now()

	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	log := m.topicLog(topicKey)

	var out []pushJob

	for _, s := range m.subs.byKey {
		if s.LogKey != topicKey || !s.pushes() {
			continue
		}

		leased := s.leased()

		for idx := max(first, s.Start, log.Base); idx < min(end, log.end()); idx++ {
			switch {
			case s.Acked[idx] || leased[idx] || s.Delivering[idx] != 0:
			case !s.wants(log, idx, now):
				s.Acked[idx] = true
			default:
				out = append(out, pushJob{lease: m.subs.leaseDelivery(s, idx), line: s.line(log.at(idx).OrderingKey)})
			}
		}
	}

	return out
}

// pushes reports whether new messages of its topic go to a push endpoint.
func (s *subscriptionState) pushes() bool {
	return s.Trigger == "" && s.open() && pushEndpoint(s.Settings.PushConfig) != ""
}

// line names the pushes that keep their order with a message of that ordering
// key, "" for none.
func (s *subscriptionState) line(orderingKey string) string {
	if orderingKey == "" || !s.Settings.EnableMessageOrdering {
		return ""
	}

	return s.Project + "/" + s.Name + "/" + orderingKey
}

// open reports whether new messages of its topic reach the subscription.
func (s *subscriptionState) open() bool { return !s.Settings.Detached && s.End == nil }

// leaseDelivery leases a message for a delivery attempt. The caller holds s.mu.
func (s *subscriptions) leaseDelivery(sub *subscriptionState, idx int) driver.PubSubTriggerLease {
	s.lastToken++
	sub.Delivering[idx] = s.lastToken

	return driver.PubSubTriggerLease{Project: sub.Project, Subscription: sub.Name, Index: idx, Token: s.lastToken}
}

// queuePush queues a push, behind the earlier ones of its line if it has one.
func (m *Mock) queuePush(ctx context.Context, j pushJob) {
	if j.line != "" {
		if first, refused := m.deliveries.wait(j); refused {
			m.refused(ctx, []driver.PubSubTriggerLease{j.lease})

			return
		} else if !first {
			return
		}
	}

	if m.deliveries.pool.Submit(func(ctx context.Context) { m.runPushes(ctx, j) }) {
		return
	}

	for more := true; more; j, more = m.nextPush(j) {
		m.refused(ctx, []driver.PubSubTriggerLease{j.lease})
	}
}

func (m *Mock) nextPush(j pushJob) (pushJob, bool) {
	if j.line == "" {
		return pushJob{}, false
	}

	return m.deliveries.next(j.line)
}

// runPushes sends a push and then the rest of its line, one after the other.
func (m *Mock) runPushes(ctx context.Context, j pushJob) {
	for more := true; more && ctx.Err() == nil; j, more = m.nextPush(j) {
		m.push(ctx, j.lease)
	}
}

// push sends one message to its endpoint. A message the endpoint accepts is
// acknowledged; any other is left to be pulled.
func (m *Mock) push(ctx context.Context, l driver.PubSubTriggerLease) {
	d, ok := m.TriggerDelivery(l)
	if !ok {
		return
	}

	body, err := json.Marshal(newPushEnvelope(&d.Message, d.Subscription))
	if err != nil || d.Endpoint == "" {
		m.settlePush(l, false)

		return
	}

	resp, err := m.deliveries.client.Do(ctx, outbound.Request{
		Method: outbound.MethodPost, URL: d.Endpoint, Body: body, Header: outbound.Header{"Content-Type": {"application/json"}},
	})

	// The state that owns the message is gone.
	if ctx.Err() != nil {
		return
	}

	m.settlePush(l, err == nil && resp.OK())
	m.countPush(ctx, l.Subscription, pushResult(resp, err), resp.Status)
}

func (m *Mock) settlePush(l driver.PubSubTriggerLease, accepted bool) {
	_ = m.subs.with(m.logKey(l.Project, l.Subscription), func(s *subscriptionState) error {
		if s.Delivering[l.Index] != l.Token {
			return nil
		}

		delete(s.Delivering, l.Index)

		if accepted {
			s.ack(l.Index)
		}

		return nil
	})
}

// refused drops deliveries the full queue did not take and counts them. Their
// messages can be pulled, and a trigger's are retried. A closed service counts
// nothing.
func (m *Mock) refused(ctx context.Context, leases []driver.PubSubTriggerLease) {
	for _, l := range leases {
		m.settlePush(l, false)

		if !m.deliveries.closed() {
			m.countPush(ctx, l.Subscription, pushDropped, 0)
		}
	}
}

func pushResult(resp outbound.Response, err error) string {
	const (
		clientErrors = 400
		serverErrors = 500
	)

	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return pushLate
	case err != nil:
		return pushUnreachable
	case resp.OK():
		return pushAcked
	case resp.Status >= serverErrors:
		return pushFailed5xx
	case resp.Status >= clientErrors:
		return pushRefused4xx
	default:
		return pushInvalid
	}
}

func (m *Mock) countPush(ctx context.Context, subscription, class string, status int) {
	dims := map[string]string{subscriptionLabel: subscription, "response_class": class}
	if status != 0 {
		dims["response_code"] = strconv.Itoa(status)
	}

	m.emitMetric(ctx, "subscription/push_request_count", 1, dims)
}

// PushTargets lists the push and trigger subscriptions a message is sent to:
// the ones that existed when it was published and are not detached.
//
//cloudemu:nointercept a read of the delivery targets; no Pub/Sub operation
func (m *Mock) PushTargets(project, topic string, index int) []driver.PubSubPushTarget {
	key := m.logKey(project, topic)

	return m.pushTargets(func(s *subscriptionState) bool {
		return s.LogKey == key && s.open() && index >= s.Start
	})
}

func (m *Mock) pushTargets(match func(*subscriptionState) bool) []driver.PubSubPushTarget {
	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	var out []driver.PubSubPushTarget

	for _, s := range m.subs.byKey {
		if !match(s) {
			continue
		}

		t := driver.PubSubPushTarget{Project: s.Project, Name: s.Name, Endpoint: pushEndpoint(s.Settings.PushConfig), Trigger: s.Trigger}

		if t.Endpoint != "" || t.Trigger != "" {
			out = append(out, t)
		}
	}

	return out
}

// pushEndpoint is the endpoint a push config names, "" for a pull subscription.
func pushEndpoint(raw json.RawMessage) string {
	var c struct {
		PushEndpoint string `json:"pushEndpoint"`
	}

	if len(raw) == 0 || json.Unmarshal(raw, &c) != nil {
		return ""
	}

	return c.PushEndpoint
}

// AckPushed acknowledges a message a push endpoint accepted, unless it was
// trimmed while it was delivered.
//
//cloudemu:nointercept the push delivery loop reports to it; no Pub/Sub operation
func (m *Mock) AckPushed(project, subscription string, index int) {
	_ = m.subs.with(m.logKey(project, subscription), func(s *subscriptionState) error {
		if index >= m.topicLog(s.LogKey).Base {
			s.ack(index)
		}

		return nil
	})
}
