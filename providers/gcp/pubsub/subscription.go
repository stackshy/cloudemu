package pubsub

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.PubSubSubscriptions = (*Mock)(nil)

const (
	defaultAckDeadlineSeconds = 10
	// defaultMessageRetention is the retention of a subscription created
	// without one: 7 days.
	defaultMessageRetention = "604800s"
	// defaultExpirationTTL is the ttl of the expiration policy a subscription
	// gets when it is created without one: 31 days.
	defaultExpirationTTL = "2678400s"
	// subscriptionActive is the state of a healthy subscription.
	subscriptionActive = "ACTIVE"
	// deletedTopicName is the topic of a subscription whose topic was deleted.
	deletedTopicName = "_deleted-topic_"

	deliveryConflictMsg = "Only one of push_config, bigquery_config, cloud_storage_config or bigtable_config may be set."
)

// subscriptions holds the subscriptions and the snapshots by scope key. mu guards all of it. It
// may be held while the logs or a topic are read, never the other way around.
type subscriptions struct {
	mu sync.Mutex
	// lastToken numbers the trigger leases. It only grows, across a restore too, so a lease of the
	// old state settles nothing.
	lastToken uint64
	byKey     map[string]*subscriptionState
	snapshots map[string]*snapshotState
}

// subscriptionState is a subscription and its cursor over the log of its topic.
// The maps are keyed by index in that log. A policy or raw config is replaced as
// a whole, never written to.
type subscriptionState struct {
	Project  string                            `json:"project"`
	Name     string                            `json:"name"`
	Settings driver.PubSubSubscriptionSettings `json:"settings"`
	// LogKey is the scope key of the topic. The log stays when the topic is
	// deleted.
	LogKey     string                  `json:"logKey"`
	CreateTime time.Time               `json:"createTime"`
	IAM        *driver.PubSubIAMPolicy `json:"iam,omitempty"`
	// Trigger names the Eventarc trigger that owns the subscription.
	Trigger string `json:"trigger,omitempty"`

	Acked            map[int]bool `json:"acked,omitempty"`
	DeliveryAttempts map[int]int  `json:"deliveryAttempts,omitempty"`
	// NotBefore is when the retry policy allows the next delivery.
	NotBefore map[int]time.Time `json:"notBefore,omitempty"`
	// Start is the first index published after the subscription was created. End
	// is set when the topic is deleted: no index from it on is delivered.
	Start int  `json:"start,omitempty"`
	End   *int `json:"end,omitempty"`

	// The leases are not saved: after a restore an unacknowledged message is
	// delivered again, as after a lapsed deadline.
	Outstanding map[string]*lease `json:"-"` // by ack id
	Delivering  map[int]uint64    `json:"-"` // tokens of the messages on their way to an endpoint or trigger

	filter filterExpr
}

// lease is a message that was handed out and not yet acknowledged.
type lease struct {
	Index    int
	Deadline time.Time
}

func (m *Mock) subscriptionKey(ctx context.Context, name string) string {
	return scope.Key(m.project(ctx), name)
}

func subscriptionNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "subscription %s not found", name)
}

// with runs fn on a subscription under the lock.
func (s *subscriptions) with(key string, fn func(*subscriptionState) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	sub, ok := s.byKey[key]
	if !ok {
		_, name, _ := scope.Split(key)

		return subscriptionNotFound(name)
	}

	return fn(sub)
}

// CreateSubscription subscribes to a topic from now on: the messages it already
// holds count as acknowledged.
func (m *Mock) CreateSubscription(
	ctx context.Context, name string, settings *driver.PubSubSubscriptionSettings,
) (*driver.PubSubSubscription, error) {
	next, topicKey, filter, err := m.newSettings(ctx, name, settings)
	if err != nil {
		return nil, err
	}

	return m.addSubscription(topicKey, &subscriptionState{Project: m.project(ctx), Name: name, Settings: *next, filter: filter})
}

// newSettings checks the settings of a new subscription and fills in the
// defaults, so that what was left out reads back as Pub/Sub sets it.
func (m *Mock) newSettings(
	ctx context.Context, name string, settings *driver.PubSubSubscriptionSettings,
) (next *driver.PubSubSubscriptionSettings, topicKey string, filter filterExpr, _ error) {
	if settings.Topic == "" {
		return nil, "", nil, invalidArg("topic must be specified")
	}

	if err := checkID("subscription", name); err != nil {
		return nil, "", nil, err
	}

	if deliveryConfigCount(settings) > 1 {
		return nil, "", nil, cerrors.New(cerrors.InvalidArgument, deliveryConflictMsg)
	}

	project := m.project(ctx)

	topicProject, topic := resourceRef(project, settings.Topic)
	if !m.hasTopic(topicProject, topic) {
		return nil, "", nil, cerrors.Newf(cerrors.NotFound, "%s not found", topic)
	}

	c := settings.Clone()
	next = &c
	next.Name = ""
	next.Topic = topicName(topicProject, topic)

	if next.AckDeadlineSeconds == 0 {
		next.AckDeadlineSeconds = defaultAckDeadlineSeconds
	} else if err := checkAckDeadline(next.AckDeadlineSeconds); err != nil {
		return nil, "", nil, err
	}

	applyDefaults(next)

	if err := m.checkSubscription(project, next); err != nil {
		return nil, "", nil, err
	}

	filter, err := parseFilter(next.Filter)
	if err != nil {
		return nil, "", nil, invalidArg("invalid filter: %s", cerrors.Message(err))
	}

	return next, scope.Key(topicProject, topic), filter, nil
}

func applyDefaults(s *driver.PubSubSubscriptionSettings) {
	if s.MessageRetentionDuration == "" {
		s.MessageRetentionDuration = defaultMessageRetention
	}

	// A policy without a ttl is the caller's choice that it never expires.
	if s.ExpirationPolicy == nil {
		s.ExpirationPolicy = &driver.PubSubExpirationPolicy{TTL: defaultExpirationTTL}
	}
}

// addSubscription stores a new subscription at the end of its topic's log.
func (m *Mock) addSubscription(topicKey string, sub *subscriptionState) (*driver.PubSubSubscription, error) {
	key := scope.Key(sub.Project, sub.Name)

	sub.LogKey, sub.CreateTime = topicKey, m.now()
	sub.fillMaps()

	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	if _, exists := m.subs.byKey[key]; exists {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "subscription %s already exists", sub.Name)
	}

	// Checked under the lock: DeleteTopic removes the topic first and then
	// orphans the subscriptions it finds.
	topicProject, topic, _ := scope.Split(topicKey)
	if !m.hasTopic(topicProject, topic) {
		return nil, cerrors.Newf(cerrors.NotFound, "%s not found", topic)
	}

	log := m.topicLog(topicKey)
	sub.Start = log.end()

	for i := log.Base; i < sub.Start; i++ {
		sub.Acked[i] = true
	}

	m.subs.byKey[key] = sub

	return m.view(sub), nil
}

// view is a copy of the subscription as reported. The caller holds m.subs.mu.
func (m *Mock) view(s *subscriptionState) *driver.PubSubSubscription {
	out := &driver.PubSubSubscription{Project: s.Project, Name: s.Name, Settings: s.Settings.Clone(), State: subscriptionActive}

	if s.End == nil {
		out.TopicMessageRetentionDuration = m.topicLog(s.LogKey).Retention
	}

	return out
}

// GetSubscription returns a subscription.
func (m *Mock) GetSubscription(ctx context.Context, name string) (*driver.PubSubSubscription, error) {
	var out *driver.PubSubSubscription

	err := m.subs.with(m.subscriptionKey(ctx, name), func(s *subscriptionState) error {
		out = m.view(s)

		return nil
	})

	return out, err
}

// UpdateSubscription applies the named fields of settings once the result is
// valid.
func (m *Mock) UpdateSubscription(
	ctx context.Context, name string, settings *driver.PubSubSubscriptionSettings, fields []string,
) (*driver.PubSubSubscription, error) {
	fields, err := parseUpdateMask("Subscription", fields)
	if err != nil {
		return nil, err
	}

	var out *driver.PubSubSubscription

	err = m.subs.with(m.subscriptionKey(ctx, name), func(s *subscriptionState) error {
		if slices.Contains(fields, maskFieldName) && settings.Name != "" && settings.Name != subscriptionName(s.Project, s.Name) {
			return invalidArg("field %q is immutable and cannot be updated", maskFieldName)
		}

		next := s.Settings
		if ferr := applySubscriptionFields(&next, &s.Settings, settings, fields); ferr != nil {
			return ferr
		}

		if deliveryConfigCount(&next) > 1 {
			return cerrors.New(cerrors.InvalidArgument, deliveryConflictMsg)
		}

		// A dead letter topic deleted since it was set must not block other
		// updates.
		checked := next
		if !slices.Contains(fields, driver.PubSubSubscriptionDeadLetterPolicy) {
			checked.DeadLetterPolicy = nil
		}

		if err := m.checkSubscription(m.project(ctx), &checked); err != nil {
			return err
		}

		s.Settings = next.Clone()
		out = m.view(s)

		return nil
	})

	return out, err
}

func applySubscriptionFields(dst, current, src *driver.PubSubSubscriptionSettings, fields []string) error {
	setters := subscriptionSetters()

	for _, f := range fields {
		if err := checkFixedSubscriptionField(f, current, src); err != nil {
			return err
		}

		if f == driver.PubSubSubscriptionAckDeadline {
			if err := checkAckDeadline(src.AckDeadlineSeconds); err != nil {
				return err
			}
		}

		if set, ok := setters[f]; ok {
			set(dst, src)
		}
	}

	return nil
}

// checkFixedSubscriptionField rejects changes to immutable subscription fields,
// while accepting masks that name a fixed field with its current value (AIP-203).
func checkFixedSubscriptionField(f string, current, src *driver.PubSubSubscriptionSettings) error {
	switch f {
	case maskFieldTopic:
		if src.Topic != current.Topic {
			return invalidArg("field %q is immutable and cannot be updated", f)
		}
	case maskFieldFilter:
		if src.Filter != current.Filter {
			return invalidArg("field %q is immutable and cannot be updated", f)
		}
	case driver.PubSubSubscriptionMessageOrdering:
		if src.EnableMessageOrdering != current.EnableMessageOrdering {
			return invalidArg("field %q is immutable and cannot be updated", f)
		}
	case driver.PubSubSubscriptionDetached:
		if src.Detached != current.Detached {
			return invalidArg("field %q is immutable and cannot be updated", f)
		}
	}

	return nil
}

// subscriptionSetters maps the mutable fields an update may name to the copy of
// that field.
func subscriptionSetters() map[string]func(dst, src *driver.PubSubSubscriptionSettings) {
	type settings = driver.PubSubSubscriptionSettings

	return map[string]func(d, s *settings){
		driver.PubSubSubscriptionAckDeadline:         func(d, s *settings) { d.AckDeadlineSeconds = s.AckDeadlineSeconds },
		driver.PubSubSubscriptionBigQueryConfig:      func(d, s *settings) { d.BigQueryConfig = s.BigQueryConfig },
		driver.PubSubSubscriptionBigtableConfig:      func(d, s *settings) { d.BigtableConfig = s.BigtableConfig },
		driver.PubSubSubscriptionCloudStorageConfig:  func(d, s *settings) { d.CloudStorageConfig = s.CloudStorageConfig },
		driver.PubSubSubscriptionDeadLetterPolicy:    func(d, s *settings) { d.DeadLetterPolicy = s.DeadLetterPolicy },
		driver.PubSubSubscriptionExactlyOnceDelivery: func(d, s *settings) { d.EnableExactlyOnceDelivery = s.EnableExactlyOnceDelivery },
		driver.PubSubSubscriptionExpirationPolicy:    func(d, s *settings) { d.ExpirationPolicy = s.ExpirationPolicy },
		driver.PubSubSubscriptionLabels:              func(d, s *settings) { d.Labels = s.Labels },
		driver.PubSubSubscriptionMessageRetention:    func(d, s *settings) { d.MessageRetentionDuration = s.MessageRetentionDuration },
		driver.PubSubSubscriptionPushConfig:          func(d, s *settings) { d.PushConfig = s.PushConfig },
		driver.PubSubSubscriptionRetainAcked:         func(d, s *settings) { d.RetainAckedMessages = s.RetainAckedMessages },
		driver.PubSubSubscriptionRetryPolicy:         func(d, s *settings) { d.RetryPolicy = s.RetryPolicy },
	}
}

// ListSubscriptions returns the subscriptions of the request's project, or of
// every project under scope.AllProjects, by project and name.
func (m *Mock) ListSubscriptions(ctx context.Context) ([]driver.PubSubSubscription, error) {
	project, every := m.project(ctx), scope.IsAllProjects(ctx)

	return m.listSubscriptions(func(s *subscriptionState) bool { return every || s.Project == project }), nil
}

// ListTopicSubscriptions returns the non-detached subscriptions attached to a
// topic of the request's project, by project and name.
func (m *Mock) ListTopicSubscriptions(ctx context.Context, topic string) ([]driver.PubSubSubscription, error) {
	project := m.project(ctx)
	if !m.hasTopic(project, topic) {
		return nil, cerrors.Newf(cerrors.NotFound, "%s not found", topic)
	}

	topicKey := scope.Key(project, topic)

	return m.listSubscriptions(func(s *subscriptionState) bool {
		return s.LogKey == topicKey && s.End == nil && !s.Settings.Detached
	}), nil
}

func (m *Mock) listSubscriptions(match func(*subscriptionState) bool) []driver.PubSubSubscription {
	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	var out []driver.PubSubSubscription

	for _, s := range m.subs.byKey {
		if match(s) {
			out = append(out, *m.view(s))
		}
	}

	slices.SortFunc(out, func(a, b driver.PubSubSubscription) int {
		return strings.Compare(subscriptionName(a.Project, a.Name), subscriptionName(b.Project, b.Name))
	})

	return out
}

// DeleteSubscription deletes a subscription.
func (m *Mock) DeleteSubscription(ctx context.Context, name string) error {
	key := m.subscriptionKey(ctx, name)

	return m.subs.with(key, func(*subscriptionState) error {
		delete(m.subs.byKey, key)

		return nil
	})
}

// DetachSubscription detaches a subscription from its topic: it drops its
// backlog and gets no more messages.
func (m *Mock) DetachSubscription(ctx context.Context, name string) error {
	return m.subs.with(m.subscriptionKey(ctx, name), func(s *subscriptionState) error {
		s.Settings.Detached = true

		return nil
	})
}

// ModifyPushConfig replaces the push config of a subscription.
func (m *Mock) ModifyPushConfig(ctx context.Context, name string, config json.RawMessage) error {
	return m.subs.with(m.subscriptionKey(ctx, name), func(s *subscriptionState) error {
		next := s.Settings
		next.PushConfig = config

		if deliveryConfigCount(&next) > 1 {
			return cerrors.New(cerrors.InvalidArgument, deliveryConflictMsg)
		}

		s.Settings.PushConfig = slices.Clone(config)

		return nil
	})
}

// GetSubscriptionIAMPolicy returns the policy of a subscription, an empty one
// when none was set.
func (m *Mock) GetSubscriptionIAMPolicy(ctx context.Context, name string) (*driver.PubSubIAMPolicy, error) {
	var out *driver.PubSubIAMPolicy

	err := m.subs.with(m.subscriptionKey(ctx, name), func(s *subscriptionState) error {
		out = currentPolicy(s.IAM)

		return nil
	})

	return out, err
}

// SetSubscriptionIAMPolicy replaces the policy of a subscription, under the etag
// rule of SetTopicIAMPolicy.
func (m *Mock) SetSubscriptionIAMPolicy(
	ctx context.Context, name string, policy *driver.PubSubIAMPolicy,
) (*driver.PubSubIAMPolicy, error) {
	var out *driver.PubSubIAMPolicy

	err := m.subs.with(m.subscriptionKey(ctx, name), func(s *subscriptionState) error {
		next, err := nextPolicy(s.IAM, policy)
		if err != nil {
			return err
		}

		s.IAM, out = next, next.Clone()

		return nil
	})

	return out, err
}

// orphanSubscriptions ends the subscriptions and snapshots of a deleted topic.
// They still drain what was published, and a new topic of the same name does
// not get them back.
func (m *Mock) orphanSubscriptions(topicKey string) {
	m.subs.mu.Lock()
	defer m.subs.mu.Unlock()

	end := m.topicLog(topicKey).end()

	for _, s := range m.subs.byKey {
		if s.LogKey == topicKey && s.End == nil {
			s.End, s.Settings.Topic = &end, deletedTopicName
		}
	}

	for _, snap := range m.subs.snapshots {
		if snap.LogKey == topicKey && snap.End == nil {
			e := end
			snap.End = &e
		}
	}
}

// save copies the subscriptions, without their leases, and the snapshots into
// snap.
func (s *subscriptions) save(snap *pubsubSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snap.LastLeaseToken = s.lastToken
	snap.Subscriptions = make(map[string]*subscriptionState, len(s.byKey))
	snap.Snapshots = make(map[string]*snapshotState, len(s.snapshots))

	for key, sub := range s.byKey {
		c := *sub
		c.Settings, c.IAM = sub.Settings.Clone(), sub.IAM.Clone()
		c.Acked, c.DeliveryAttempts, c.NotBefore = maps.Clone(sub.Acked), maps.Clone(sub.DeliveryAttempts), maps.Clone(sub.NotBefore)
		snap.Subscriptions[key] = &c
	}

	for key, st := range s.snapshots {
		c := *st
		c.Acked = maps.Clone(st.Acked)
		snap.Snapshots[key] = &c
	}
}

// load replaces the subscriptions and the snapshots with the saved ones.
func (s *subscriptions) load(snap *pubsubSnapshot) error {
	subs := make(map[string]*subscriptionState, len(snap.Subscriptions))

	for key, sub := range snap.Subscriptions {
		filter, err := parseFilter(sub.Settings.Filter)
		if err != nil {
			return err
		}

		sub.filter = filter
		sub.fillMaps()
		subs[key] = sub
	}

	snaps := make(map[string]*snapshotState, len(snap.Snapshots))
	maps.Copy(snaps, snap.Snapshots)

	s.mu.Lock()
	defer s.mu.Unlock()

	s.byKey, s.snapshots, s.lastToken = subs, snaps, max(s.lastToken, snap.LastLeaseToken)

	return nil
}

func (s *subscriptionState) fillMaps() {
	s.Acked, s.DeliveryAttempts, s.NotBefore = orEmpty(s.Acked), orEmpty(s.DeliveryAttempts), orEmpty(s.NotBefore)
	s.Outstanding, s.Delivering = map[string]*lease{}, map[int]uint64{}
}

func orEmpty[V any](m map[int]V) map[int]V {
	if m == nil {
		return map[int]V{}
	}

	return m
}

func subscriptionName(project, name string) string {
	return idgen.GCPID(project, "subscriptions", name)
}

// resourceRef splits a resource reference: a full name names its own project, a
// short one is in project.
func resourceRef(project, ref string) (refProject, name string) {
	if p := scope.FromPath(ref); p != "" {
		project = p
	}

	return project, shortName(ref)
}
