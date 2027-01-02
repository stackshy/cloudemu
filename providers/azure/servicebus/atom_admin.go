package servicebus

import (
	"cmp"
	"context"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ driver.AzureAtomEntities = (*Mock)(nil)

func (m *Mock) putQueueInState(
	ctx context.Context, st *namespaceState, name string, in *driver.AzureQueueSettings,
) (*driver.AzureQueue, error) {
	settings := in.Clone()
	incomingAuth := settings.AuthorizationRules
	settings.AuthorizationRules = nil
	name = entityKey(st.Queues, name)
	rec, existed := st.Queues[name]

	if err := cmp.Or(checkQueueTier(st, &settings), checkQueueLimits(&settings, rec)); err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()

	var existingAuth map[string]*authRuleRecord
	if existed {
		existingAuth = rec.AuthRules
	}

	nextAuth, err := buildEntityAuthRules(existingAuth, incomingAuth, now)
	if err != nil {
		return nil, err
	}

	fillQueueDefaults(&settings)

	cfg := &driver.QueueConfig{
		Name:                       st.Name + "/" + name,
		VisibilityTimeout:          lockDurationSeconds(settings.LockDuration),
		DeadLetterOnExpiration:     settings.DeadLetteringOnExpiration,
		RequiresDuplicateDetection: settings.RequiresDuplicateDetection,
		DuplicateDetectionWindow:   dupDetectionWindow(settings.DuplicateDetectionHistoryTimeWindow),
		RequiresSession:            settings.RequiresSession,
	}

	if !existed {
		rec = &queueRecord{AuthRules: map[string]*authRuleRecord{}, CreatedAt: now}
		st.Queues[name] = rec
	}

	rec.URL, rec.DeadLetterURL, err = m.putStores(ctx, rec.URL, rec.DeadLetterURL, cfg, int(settings.MaxDeliveryCount))
	if err != nil {
		return nil, err
	}

	if nextAuth != nil {
		rec.AuthRules = nextAuth
	}

	rec.Settings, rec.UpdatedAt = settings, now

	return m.queue(ctx, st, name, rec), nil
}

const (
	entityKindQueue = "queue"
	entityKindTopic = "topic"
)

func checkEntityName(kind, name string) error {
	if validQueueOrTopicName(name) {
		return nil
	}

	return badRequest("The %s name '%s' is invalid. %s", kind, name, invalidQueueTopicNameMsg)
}

// checkARMEntityName also accepts "~", which ARM uses for "/" in a name. See "Entity names with forward slashes" in
// https://learn.microsoft.com/en-us/azure/service-bus-messaging/service-bus-resource-manager-exceptions
func checkARMEntityName(kind, name string) error {
	if validQueueOrTopicName(strings.ReplaceAll(name, "~", "/")) {
		return nil
	}

	return checkEntityName(kind, name)
}

func checkEntityCreateConflict(st *namespaceState, kind, name string) error {
	same, other := hasKeyFold(st.Topics, name), hasKeyFold(st.Queues, name)
	if kind == entityKindQueue {
		same, other = other, same
	}

	if same {
		return cerrors.Newf(cerrors.AlreadyExists, "%s already exists: %s", kind, name)
	}

	if other {
		return cerrors.Newf(cerrors.AlreadyExists, "entity already exists: %s", name)
	}

	return nil
}

func createNamespaceEntity[T any](
	m *Mock, ns driver.AzureNamespaceRef, kind, name string,
	put func(*namespaceState) (T, error),
) (T, error) {
	var out T

	err := m.editNamespace(ns, func(st *namespaceState) error {
		if err := cmp.Or(checkEntityName(kind, name), checkEntityCreateConflict(st, kind, name)); err != nil {
			return err
		}

		var perr error

		out, perr = put(st)

		return perr
	})

	return out, err
}

// CreateNamespaceQueue creates a new queue, failing with AlreadyExists if a
// queue or topic with the same name already exists in the namespace.
func (m *Mock) CreateNamespaceQueue(
	ctx context.Context, ns driver.AzureNamespaceRef, name string, in *driver.AzureQueueSettings,
) (*driver.AzureQueue, error) {
	return createNamespaceEntity(m, ns, entityKindQueue, name, func(st *namespaceState) (*driver.AzureQueue, error) {
		return m.putQueueInState(ctx, st, name, in)
	})
}

// UpdateNamespaceQueue updates an existing queue, failing with NotFound if it
// does not exist.
func (m *Mock) UpdateNamespaceQueue(
	ctx context.Context, ns driver.AzureNamespaceRef, name string, in *driver.AzureQueueSettings,
) (*driver.AzureQueue, error) {
	var out *driver.AzureQueue

	err := m.editNamespace(ns, func(st *namespaceState) error {
		if !hasKeyFold(st.Queues, name) {
			return cerrors.Newf(cerrors.NotFound, "queue not found: %s", name)
		}

		var qerr error

		out, qerr = m.putQueueInState(ctx, st, name, in)

		return qerr
	})

	return out, err
}

func (m *Mock) putTopicInState(
	ctx context.Context, st *namespaceState, name string, in *driver.AzureTopicSettings,
) (*driver.AzureTopic, error) {
	settings := in.Clone()
	incomingAuth := settings.AuthorizationRules
	settings.AuthorizationRules = nil
	name = entityKey(st.Topics, name)
	rec, existed := st.Topics[name]

	if err := cmp.Or(checkTopicTier(st, &settings), checkTopicLimits(&settings, rec)); err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()

	var existingAuth map[string]*authRuleRecord
	if existed {
		existingAuth = rec.AuthRules
	}

	nextAuth, err := buildEntityAuthRules(existingAuth, incomingAuth, now)
	if err != nil {
		return nil, err
	}

	fillTopicDefaults(&settings)

	if existed && len(rec.Subs) > 0 {
		if err := m.propagateTopicDupWindow(ctx, rec, settings.DuplicateDetectionHistoryTimeWindow); err != nil {
			return nil, err
		}
	}

	if !existed {
		rec = &topicRecord{Subs: map[string]*subscriptionRecord{}, AuthRules: map[string]*authRuleRecord{}, CreatedAt: now}
		st.Topics[name] = rec
	}

	if nextAuth != nil {
		rec.AuthRules = nextAuth
	}

	rec.Settings, rec.UpdatedAt = settings, now

	return rec.topic(st, name), nil
}

// CreateTopic creates a new topic, failing with AlreadyExists if a topic or
// queue with the same name already exists in the namespace.
func (m *Mock) CreateTopic(
	ctx context.Context, ns driver.AzureNamespaceRef, name string, in *driver.AzureTopicSettings,
) (*driver.AzureTopic, error) {
	return createNamespaceEntity(m, ns, entityKindTopic, name, func(st *namespaceState) (*driver.AzureTopic, error) {
		return m.putTopicInState(ctx, st, name, in)
	})
}

// UpdateTopic updates an existing topic, failing with NotFound if it does not
// exist.
func (m *Mock) UpdateTopic(
	ctx context.Context, ns driver.AzureNamespaceRef, name string, in *driver.AzureTopicSettings,
) (*driver.AzureTopic, error) {
	var out *driver.AzureTopic

	err := m.editNamespace(ns, func(st *namespaceState) error {
		if !hasKeyFold(st.Topics, name) {
			return topicNotFound(name)
		}

		var terr error

		out, terr = m.putTopicInState(ctx, st, name, in)

		return terr
	})

	return out, err
}

// GetNamespaceEntity returns the queue or topic named name within ns, or a
// discovery list of immediate child entities when name is empty or a prefix.
func (m *Mock) GetNamespaceEntity(ctx context.Context, ns driver.AzureNamespaceRef, name string) (*driver.AzureAtomEntity, error) {
	st, err := m.getNamespace(ns)
	if err != nil {
		return nil, err
	}

	if name != "" {
		if key := entityKey(st.Queues, name); st.Queues[key] != nil {
			return &driver.AzureAtomEntity{Queue: m.queue(ctx, st, key, st.Queues[key])}, nil
		}

		if key := entityKey(st.Topics, name); st.Topics[key] != nil {
			return &driver.AzureAtomEntity{Topic: st.Topics[key].topic(st, key)}, nil
		}
	}

	prefix := ""
	if name != "" {
		prefix = strings.TrimRight(name, "/") + "/"
	}

	childQueues := m.immediateChildQueues(ctx, st, prefix)
	childTopics := immediateChildTopics(st, prefix)
	childPrefixes := immediateChildPrefixes(st, prefix)

	if name != "" && len(childQueues) == 0 && len(childTopics) == 0 && len(childPrefixes) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "entity not found: %s", name)
	}

	return &driver.AzureAtomEntity{
		ChildQueues:   childQueues,
		ChildTopics:   childTopics,
		ChildPrefixes: childPrefixes,
	}, nil
}

func immediateChildPrefixes(st *namespaceState, prefix string) []string {
	seen := map[string]struct{}{}
	add := func(name string) {
		rest, ok := strings.CutPrefix(name, prefix)
		if !ok {
			return
		}

		head, _, hasSlash := strings.Cut(rest, "/")
		if !hasSlash || head == "" {
			return
		}

		vp := prefix + head
		if _, isQ := st.Queues[vp]; isQ {
			return
		}

		if _, isT := st.Topics[vp]; isT {
			return
		}

		seen[vp] = struct{}{}
	}

	for k := range st.Queues {
		add(k)
	}

	for k := range st.Topics {
		add(k)
	}

	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}

	sort.Strings(out)

	return out
}

func isImmediateChild(name, prefix string) bool {
	if prefix == "" {
		return !strings.Contains(name, "/")
	}

	rest, ok := strings.CutPrefix(name, prefix)

	return ok && rest != "" && !strings.Contains(rest, "/")
}

func (m *Mock) immediateChildQueues(ctx context.Context, st *namespaceState, prefix string) []driver.AzureQueue {
	var names []string

	for k := range st.Queues {
		if isImmediateChild(k, prefix) {
			names = append(names, k)
		}
	}

	sort.Strings(names)

	out := make([]driver.AzureQueue, 0, len(names))
	for _, k := range names {
		out = append(out, *m.queue(ctx, st, k, st.Queues[k]))
	}

	return out
}

func immediateChildTopics(st *namespaceState, prefix string) []driver.AzureTopic {
	var names []string

	for k := range st.Topics {
		if isImmediateChild(k, prefix) {
			names = append(names, k)
		}
	}

	sort.Strings(names)

	out := make([]driver.AzureTopic, 0, len(names))
	for _, k := range names {
		out = append(out, *st.Topics[k].topic(st, k))
	}

	return out
}

// DeleteNamespaceEntity deletes the queue or topic named name within ns, or
// returns NotFound when neither exists.
func (m *Mock) DeleteNamespaceEntity(ctx context.Context, ns driver.AzureNamespaceRef, name string) error {
	var deletedType string

	err := m.editNamespace(ns, func(st *namespaceState) error {
		if key := entityKey(st.Queues, name); st.Queues[key] != nil {
			name = key
			rec := st.Queues[key]
			delete(st.Queues, name)
			m.deleteStores(ctx, rec.URL, rec.DeadLetterURL)

			deletedType = "Microsoft.ServiceBus/namespaces/queues"

			return nil
		}

		if key := entityKey(st.Topics, name); st.Topics[key] != nil {
			name = key
			rec := st.Topics[key]
			delete(st.Topics, name)
			m.deleteStores(ctx, rec.storeURLs()...)

			deletedType = "Microsoft.ServiceBus/namespaces/topics"

			return nil
		}

		return cerrors.Newf(cerrors.NotFound, "entity not found: %s", name)
	})

	if deletedType != "" {
		m.Extensions().Deleted(ctx, &err, ns.Subscription, ns.ResourceGroup, deletedType, ns.Name, name)
	}

	return err
}

func (m *Mock) putSubscriptionInTopic(
	ctx context.Context, st *namespaceState, t *topicRecord, topic, name string, in *driver.AzureSubscriptionSettings,
) (*driver.AzureSubscription, error) {
	if !validSubscriptionName(name) {
		return nil, badRequest("The subscription name '%s' is invalid. %s", name, invalidSubRuleNameMsg)
	}

	settings := in.Clone()
	defaultRule := settings.DefaultRule
	initRuleName := cmp.Or(settings.DefaultRuleName, defaultRuleName)
	settings.DefaultRule = nil
	settings.DefaultRuleName = ""
	topic, name = entityKey(st.Topics, topic), entityKey(t.Subs, name)
	rec, existed := t.Subs[name]

	if !existed {
		if err := validateNewSubscriptionDefaultRule(initRuleName, defaultRule); err != nil {
			return nil, err
		}
	}

	if err := checkSubscriptionLimits(&settings, rec); err != nil {
		return nil, err
	}

	fillSubscriptionDefaults(&settings)

	now := m.opts.Clock.Now().UTC()
	cfg := &driver.QueueConfig{
		Name:                       st.Name + "/" + topic + "/" + subscriptionSegment + "/" + name,
		VisibilityTimeout:          lockDurationSeconds(settings.LockDuration),
		DeadLetterOnExpiration:     settings.DeadLetteringOnExpiration,
		RequiresDuplicateDetection: t.Settings.RequiresDuplicateDetection,
		DuplicateDetectionWindow:   dupDetectionWindow(t.Settings.DuplicateDetectionHistoryTimeWindow),
		RequiresSession:            settings.RequiresSession,
	}

	if !existed {
		initRule := &driver.AzureRuleSettings{}
		if defaultRule != nil {
			initRule = defaultRule
		}

		rec = &subscriptionRecord{
			Rules: map[string]*driver.AzureRuleSettings{initRuleName: normalizeRule(initRule)}, CreatedAt: now,
		}
		t.Subs[name] = rec
	}

	var err error

	rec.URL, rec.DeadLetterURL, err = m.putStores(ctx, rec.URL, rec.DeadLetterURL, cfg, int(settings.MaxDeliveryCount))
	if err != nil {
		return nil, err
	}

	rec.Settings, rec.UpdatedAt = settings, now

	return m.subscription(ctx, name, rec), nil
}

func validateNewSubscriptionDefaultRule(name string, defaultRule *driver.AzureRuleSettings) error {
	if err := checkRuleName(name); err != nil {
		return err
	}

	if defaultRule != nil {
		return checkRuleLimits(defaultRule)
	}

	return nil
}

// CreateSubscription creates a new subscription under topic, failing with
// AlreadyExists if it already exists.
func (m *Mock) CreateSubscription(
	ctx context.Context, ns driver.AzureNamespaceRef, topic, name string, in *driver.AzureSubscriptionSettings,
) (*driver.AzureSubscription, error) {
	var out *driver.AzureSubscription

	err := m.editTopic(ns, topic, func(st *namespaceState, t *topicRecord) error {
		if hasKeyFold(t.Subs, name) {
			return cerrors.Newf(cerrors.AlreadyExists, "subscription already exists: %s", name)
		}

		var serr error

		out, serr = m.putSubscriptionInTopic(ctx, st, t, topic, name, in)

		return serr
	})

	return out, err
}

// UpdateSubscription updates an existing subscription under topic, failing with
// NotFound if it does not exist.
func (m *Mock) UpdateSubscription(
	ctx context.Context, ns driver.AzureNamespaceRef, topic, name string, in *driver.AzureSubscriptionSettings,
) (*driver.AzureSubscription, error) {
	var out *driver.AzureSubscription

	err := m.editTopic(ns, topic, func(st *namespaceState, t *topicRecord) error {
		if !hasKeyFold(t.Subs, name) {
			return subscriptionNotFound(name)
		}

		var serr error

		out, serr = m.putSubscriptionInTopic(ctx, st, t, topic, name, in)

		return serr
	})

	return out, err
}

// DeleteNamespaceSubscription deletes the subscription named name under topic,
// returning NotFound when the topic or subscription does not exist.
func (m *Mock) DeleteNamespaceSubscription(ctx context.Context, ns driver.AzureNamespaceRef, topic, name string) error {
	var deleted bool

	err := m.editTopic(ns, topic, func(_ *namespaceState, t *topicRecord) error {
		name = entityKey(t.Subs, name)

		rec, ok := t.Subs[name]
		if !ok {
			return subscriptionNotFound(name)
		}

		delete(t.Subs, name)
		m.deleteStores(ctx, rec.URL, rec.DeadLetterURL)

		deleted = true

		return nil
	})

	if deleted {
		m.Extensions().Deleted(ctx, &err, ns.Subscription, ns.ResourceGroup,
			"Microsoft.ServiceBus/namespaces/topics/subscriptions", ns.Name, topic, name)
	}

	return err
}

// CreateRule creates a new filter rule on a subscription, failing with
// AlreadyExists if it already exists.
func (m *Mock) CreateRule(
	_ context.Context, sub *driver.AzureSubscriptionRef, name string, in *driver.AzureRuleSettings,
) (*driver.AzureRule, error) {
	if err := checkRuleName(name); err != nil {
		return nil, err
	}

	if err := checkRuleLimits(in); err != nil {
		return nil, err
	}

	rule := normalizeRule(in)

	var conflict error

	err := m.editSubscription(sub, func(rec *subscriptionRecord) {
		if hasKeyFold(rec.Rules, name) {
			conflict = cerrors.Newf(cerrors.AlreadyExists, "rule already exists: %s", name)
			return
		}

		rec.Rules[name] = rule
	})
	if err != nil {
		return nil, err
	}

	if conflict != nil {
		return nil, conflict
	}

	return &driver.AzureRule{Name: name, Settings: *rule.Clone()}, nil
}

// UpdateRule updates an existing filter rule on a subscription, failing with
// NotFound if it does not exist.
func (m *Mock) UpdateRule(
	_ context.Context, sub *driver.AzureSubscriptionRef, name string, in *driver.AzureRuleSettings,
) (*driver.AzureRule, error) {
	if err := checkRuleName(name); err != nil {
		return nil, err
	}

	if err := checkRuleLimits(in); err != nil {
		return nil, err
	}

	rule := normalizeRule(in)

	var missing error

	err := m.editSubscription(sub, func(rec *subscriptionRecord) {
		name = entityKey(rec.Rules, name)

		if _, exists := rec.Rules[name]; !exists {
			missing = cerrors.Newf(cerrors.NotFound, "rule not found: %s", name)
			return
		}

		rec.Rules[name] = rule
	})
	if err != nil {
		return nil, err
	}

	if missing != nil {
		return nil, missing
	}

	return &driver.AzureRule{Name: name, Settings: *rule.Clone()}, nil
}

// DeleteNamespaceRule deletes the filter rule named name on sub, returning
// NotFound when the rule does not exist.
func (m *Mock) DeleteNamespaceRule(ctx context.Context, sub *driver.AzureSubscriptionRef, name string) error {
	var (
		deleted bool
		missing error
	)

	err := m.editSubscription(sub, func(rec *subscriptionRecord) {
		name = entityKey(rec.Rules, name)

		if _, exists := rec.Rules[name]; !exists {
			missing = cerrors.Newf(cerrors.NotFound, "rule not found: %s", name)
			return
		}

		delete(rec.Rules, name)

		deleted = true
	})
	if err != nil {
		return err
	}

	if missing != nil {
		return missing
	}

	if deleted {
		m.Extensions().Deleted(ctx, &err, sub.Namespace.Subscription, sub.Namespace.ResourceGroup,
			"Microsoft.ServiceBus/namespaces/topics/subscriptions/rules",
			sub.Namespace.Name, sub.Topic, sub.Name, name)
	}

	return nil
}
