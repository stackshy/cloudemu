package eventgrid

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// systemTopicData is a stored system topic with its event subscriptions: the
// ARM properties by name.
type systemTopicData struct {
	Topic         driver.EventGridSystemTopic `json:"topic"`
	Subscriptions map[string]json.RawMessage  `json:"subscriptions,omitempty"`
}

// systemRuleKey is the name of the delivery rule of a system topic's event
// subscription. Several system topics can share a source and so a delivery bus,
// so it holds the topic.
func systemRuleKey(topic driver.EventGridRef, name string) string {
	return refKey(topic) + "|" + name
}

// CreateOrUpdateSystemTopic creates or replaces a system topic. Its source gets
// a delivery bus at once, so the source can publish before anyone subscribes.
func (m *Mock) CreateOrUpdateSystemTopic(
	_ context.Context, ref driver.EventGridRef, in driver.EventGridSystemTopicInput,
) (*driver.EventGridSystemTopic, error) {
	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	if !m.systemTopics.Has(refKey(ref)) {
		m.systemTopics.Set(refKey(ref), &systemTopicData{
			Topic:         driver.EventGridSystemTopic{Subscription: ref.Subscription, ResourceGroup: ref.ResourceGroup, Name: ref.Name},
			Subscriptions: map[string]json.RawMessage{},
		})
	}

	var (
		oldBus string
		subs   map[string]json.RawMessage
	)

	out, err := m.editSystemTopic(ref, func(d *systemTopicData) {
		oldBus, subs = deliveryBusName(d.Topic.Source), maps.Clone(d.Subscriptions)

		d.Topic.Location = cmp.Or(in.Location, defaultLocation)
		d.Topic.Tags = maps.Clone(in.Tags)

		if in.Source != "" {
			d.Topic.Source, d.Topic.TopicType = in.Source, in.TopicType
		}
	})
	if err != nil {
		return nil, err
	}

	bus := deliveryBusName(out.Source)
	m.ensureDeliveryBus(bus)

	if bus != oldBus {
		for name, props := range subs {
			m.deleteDeliveryRule(oldBus, systemRuleKey(ref, name))
			m.putDeliveryRule(bus, systemRuleKey(ref, name), string(props))
		}
	}

	return out, nil
}

// SetSystemTopicTags replaces the tags of a system topic.
func (m *Mock) SetSystemTopicTags(
	_ context.Context, ref driver.EventGridRef, tags map[string]string,
) (*driver.EventGridSystemTopic, error) {
	return m.editSystemTopic(ref, func(d *systemTopicData) { d.Topic.Tags = maps.Clone(tags) })
}

// editSystemTopic changes a stored system topic and returns a copy of the
// result.
func (m *Mock) editSystemTopic(ref driver.EventGridRef, fn func(d *systemTopicData)) (*driver.EventGridSystemTopic, error) {
	var out driver.EventGridSystemTopic

	found, _ := m.systemTopics.Mutate(refKey(ref), func(d **systemTopicData) error {
		fn(*d)
		out = (*d).Topic.Clone()

		return nil
	})
	if !found {
		return nil, errSystemTopicNotFound()
	}

	return &out, nil
}

// GetSystemTopic returns one system topic.
func (m *Mock) GetSystemTopic(_ context.Context, ref driver.EventGridRef) (*driver.EventGridSystemTopic, error) {
	d, ok := m.systemTopics.Get(refKey(ref))
	if !ok {
		return nil, errSystemTopicNotFound()
	}

	out := d.Topic.Clone()

	return &out, nil
}

// DeleteSystemTopic deletes a system topic with its event subscriptions.
func (m *Mock) DeleteSystemTopic(ctx context.Context, ref driver.EventGridRef) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Subscription, ref.ResourceGroup, "Microsoft.EventGrid/systemTopics", ref.Name)

	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	return m.dropSystemTopic(refKey(ref)), nil
}

// dropSystemTopic deletes the system topic at key and stops its deliveries.
// Another system topic on the same source may share the delivery bus, so only
// the rules go. The caller holds resourceMu.
func (m *Mock) dropSystemTopic(key string) bool {
	d, ok := m.systemTopics.Get(key)
	if !ok {
		return false
	}

	m.systemTopics.Delete(key)

	for name := range d.Subscriptions {
		m.deleteDeliveryRule(deliveryBusName(d.Topic.Source), systemRuleKey(d.ref(), name))
	}

	return true
}

// ListSystemTopics returns a resource group's system topics, or a
// subscription's when resourceGroup is empty, ordered by name.
func (m *Mock) ListSystemTopics(
	_ context.Context, subscription, resourceGroup string,
) ([]driver.EventGridSystemTopic, error) {
	return listInScope(m.systemTopics.All(), subscription, resourceGroup, (*systemTopicData).ref,
		func(d *systemTopicData) driver.EventGridSystemTopic { return d.Topic.Clone() }), nil
}

func (d *systemTopicData) ref() driver.EventGridRef {
	return driver.EventGridRef{Subscription: d.Topic.Subscription, ResourceGroup: d.Topic.ResourceGroup, Name: d.Topic.Name}
}

// PutSystemTopicSubscription creates or replaces an event subscription and
// delivers the matching events of the topic's source from then on.
func (m *Mock) PutSystemTopicSubscription(ctx context.Context, topic driver.EventGridRef, sub driver.EventGridSubscription) error {
	if sub.Name == "" {
		return errors.New(errors.InvalidArgument, "subscription name is required")
	}

	source, err := m.storeSystemSubscription(topic, sub)
	if err != nil {
		return err
	}

	m.validateSubscription(ctx, sub.Name, source, string(sub.Properties))

	return nil
}

// storeSystemSubscription saves sub with its delivery rule and returns the
// topic's source.
func (m *Mock) storeSystemSubscription(topic driver.EventGridRef, sub driver.EventGridSubscription) (string, error) {
	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	out, err := m.editSystemTopic(topic, func(d *systemTopicData) { d.Subscriptions[sub.Name] = slices.Clone(sub.Properties) })
	if err != nil {
		return "", err
	}

	m.putDeliveryRule(deliveryBusName(out.Source), systemRuleKey(topic, sub.Name), string(sub.Properties))

	return out.Source, nil
}

// GetSystemTopicSubscription returns one event subscription.
func (m *Mock) GetSystemTopicSubscription(
	_ context.Context, topic driver.EventGridRef, name string,
) (*driver.EventGridSubscription, error) {
	d, ok := m.systemTopics.Get(refKey(topic))
	if !ok {
		return nil, errSystemTopicNotFound()
	}

	props, ok := d.Subscriptions[name]
	if !ok {
		return nil, errSubscriptionNotFound()
	}

	return &driver.EventGridSubscription{Name: name, Properties: slices.Clone(props)}, nil
}

// DeleteSystemTopicSubscription deletes an event subscription.
func (m *Mock) DeleteSystemTopicSubscription(ctx context.Context, topic driver.EventGridRef, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, topic.Subscription, topic.ResourceGroup, "Microsoft.EventGrid/systemTopics/eventSubscriptions",
		topic.Name, name)

	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	existed := false

	out, err := m.editSystemTopic(topic, func(d *systemTopicData) {
		_, existed = d.Subscriptions[name]
		delete(d.Subscriptions, name)
	})
	if err != nil || !existed {
		return false, nil //nolint:nilerr // an absent system topic has no subscription to delete
	}

	m.deleteDeliveryRule(deliveryBusName(out.Source), systemRuleKey(topic, name))

	return true, nil
}

// ListSystemTopicSubscriptions returns a system topic's event subscriptions,
// ordered by name.
func (m *Mock) ListSystemTopicSubscriptions(_ context.Context, topic driver.EventGridRef) ([]driver.EventGridSubscription, error) {
	d, ok := m.systemTopics.Get(refKey(topic))
	if !ok {
		return nil, errSystemTopicNotFound()
	}

	out := make([]driver.EventGridSubscription, 0, len(d.Subscriptions))
	for _, name := range slices.Sorted(maps.Keys(d.Subscriptions)) {
		out = append(out, driver.EventGridSubscription{Name: name, Properties: slices.Clone(d.Subscriptions[name])})
	}

	return out, nil
}

// purgeSystemTopics deletes a resource group's system topics. The caller holds
// resourceMu.
func (m *Mock) purgeSystemTopics(subscription, resourceGroup string) {
	for key, d := range m.systemTopics.All() {
		sc := scope.Scope{Subscription: d.Topic.Subscription, ResourceGroup: d.Topic.ResourceGroup}
		if sc.InResourceGroup(subscription, resourceGroup) {
			m.dropSystemTopic(key)
		}
	}
}

// deliveryBusName names the delivery bus of an event source. For a resource it
// is the last segment of the id, such as the storage account name, which the
// producer puts in Event.EventBus. For a subscription or resource group it is
// the lowercased id, where PublishResourceEvents publishes.
func deliveryBusName(source string) string {
	trimmed := strings.TrimRight(source, "/")
	if !isResourceScope(trimmed) {
		return strings.ToLower(trimmed)
	}

	return resourceLeafName(trimmed)
}

// isResourceScope reports whether an ARM id names a single resource, not a
// subscription or resource group.
func isResourceScope(id string) bool {
	return strings.Contains(strings.ToLower(id), "/providers/")
}

// ensureDeliveryBus makes sure the delivery bus of an event source exists. It
// lives in systemBuses, so no custom topic call sees it.
func (m *Mock) ensureDeliveryBus(name string) {
	if name == "" {
		return
	}

	m.systemBuses.SetIfAbsent(name, &busData{
		info:   driver.EventBusInfo{Name: name, State: activeTopicState},
		rules:  memstore.New[*ruleData](),
		events: []driver.Event{},
	})
}

// putDeliveryRule makes an event subscription a rule of its source's delivery
// bus, as PutRule does for a custom topic. properties is the ARM properties
// object with the destination and the filter.
func (m *Mock) putDeliveryRule(busName, ruleName, properties string) {
	m.ensureDeliveryBus(busName)

	bd, ok := m.systemBuses.Get(busName)
	if !ok {
		return // the event source is empty
	}

	bd.rules.Set(ruleName, &ruleData{
		rule: driver.Rule{
			Name:        ruleName,
			EventBus:    busName,
			Description: properties,
			State:       defaultRuleState,
			Targets:     []driver.Target{},
			CreatedAt:   m.opts.Clock.Now().UTC().Format(time.RFC3339),
		},
		targets: memstore.New[driver.Target](),
		filter:  parseSubscriptionFilter(properties),
		dest:    parseSubscriptionDestination(properties),
	})
}

// deleteDeliveryRule stops the deliveries of an event subscription.
func (m *Mock) deleteDeliveryRule(busName, ruleName string) {
	if bd, ok := m.systemBuses.Get(busName); ok {
		bd.rules.Delete(ruleName)
	}
}

// listInScope returns copies of the stored resources of a resource group, or of
// a subscription when resourceGroup is empty, ordered by name and then by
// resource group.
func listInScope[D, T any](
	stored map[string]D, subscription, resourceGroup string, ref func(D) driver.EventGridRef, clone func(D) T,
) []T {
	matched := make([]D, 0, len(stored))

	for _, d := range stored {
		r := ref(d)
		if strings.EqualFold(r.Subscription, subscription) && (resourceGroup == "" || strings.EqualFold(r.ResourceGroup, resourceGroup)) {
			matched = append(matched, d)
		}
	}

	slices.SortFunc(matched, func(a, b D) int {
		x, y := ref(a), ref(b)
		return cmp.Or(cmp.Compare(x.Name, y.Name), cmp.Compare(x.ResourceGroup, y.ResourceGroup))
	})

	out := make([]T, 0, len(matched))
	for _, d := range matched {
		out = append(out, clone(d))
	}

	return out
}

func errSystemTopicNotFound() error { return errors.New(errors.NotFound, "system topic not found") }

func errSubscriptionNotFound() error {
	return errors.New(errors.NotFound, "event subscription not found")
}
