// Package eventgrid provides an in-memory mock implementation of Azure Event Grid.
package eventgrid

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/outbound"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	maxEventHistory  = 1000
	defaultRuleState = "ENABLED"
	activeTopicState = "ACTIVE"
	resourceProvider = "Microsoft.EventGrid"
	resourceType     = "topics"
	// defaultInputSchema is the event schema a topic accepts when the caller
	// doesn't specify one, matching real Event Grid's default.
	defaultInputSchema = "EventGridSchema"
	// defaultPublicNetworkAccess is the public-network-access setting a topic
	// gets when the caller doesn't specify one, matching real Event Grid.
	defaultPublicNetworkAccess = "Enabled"
)

// Compile-time check that Mock implements driver.EventBus.
var _ driver.EventBus = (*Mock)(nil)

type ruleData struct {
	rule    driver.Rule
	targets *memstore.Store[driver.Target] //clonegen:share
	// filter and dest are parsed from rule.Description (the raw ARM
	// EventSubscription properties JSON): Event Grid's subscription filter
	// and destination shapes have no equivalent in the portable eventbus
	// driver, so PutRule derives them here for PutEvents to apply/deliver to.
	filter subscriptionFilter
	dest   subscriptionDestination
}

type busData struct {
	info  driver.EventBusInfo
	rules *memstore.Store[*ruleData] //clonegen:share
	// events is append-only: a writer appends past the length every published
	// copy sees, so clones share the array.
	events []driver.Event //clonegen:share
}

// ServiceBusDeliverer enqueues an Event Grid event envelope into a Service Bus
// queue or topic identified by name (the leaf of the destination's ARM
// resourceId). The servicebus.Mock satisfies this via DeliverExternal, enabling
// EventGrid -> ServiceBusQueue/ServiceBusTopic delivery.
type ServiceBusDeliverer interface {
	DeliverExternal(ctx context.Context, name, body string) error
}

// FunctionInvoker asynchronously invokes an Azure Function app by name with the
// event envelope. The functions.Mock satisfies this via InvokeExternal, enabling
// EventGrid -> AzureFunction delivery.
type FunctionInvoker interface {
	InvokeExternal(ctx context.Context, name string, payload []byte) error
}

// Mock is an in-memory mock implementation of Azure Event Grid.
type Mock struct {
	buses *memstore.Store[*busData]
	// systemBuses backs system-topic delivery. It is a store distinct from
	// buses (user-facing custom topics) so a system topic's delivery bus and a
	// custom topic can share a name (e.g. the fixed storage-account name a Blob
	// Storage system topic keys on) without either clobbering or leaking into
	// the other. The custom-topic CRUD paths (Create/Update/Delete/ListEventBus,
	// PutRule) never touch it; it is managed only through the SystemDelivery*
	// methods and consulted by PutEvents for system-topic-sourced events.
	systemBuses *memstore.Store[*busData]
	opts        *config.Options
	monitoring  mondriver.Monitoring
	httpClient  outbound.Client
	serviceBus  ServiceBusDeliverer
	functions   FunctionInvoker
	// storageQueue delivers to StorageQueue destinations. It reuses the same
	// ServiceBusDeliverer contract as serviceBus (DeliverExternal(ctx, name,
	// body) enqueues by name) because the Azure Queue Storage provider is the
	// same servicebus.Mock implementation, wired as a distinct instance.
	storageQueue ServiceBusDeliverer
	// namespaces holds the Event Grid namespaces (v2) and their pull queues.
	namespaces *namespaceStore
	// deliveries runs the webhook deliveries and the publishes
	// PublishInBackground queues; Close and Restore stop them.
	deliveries *lifecycle.Pool
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// SetServiceBusDeliverer wires the Service Bus backend so PutEvents delivers to
// ServiceBusQueue/ServiceBusTopic subscription destinations.
func (m *Mock) SetServiceBusDeliverer(d ServiceBusDeliverer) {
	m.serviceBus = d
}

// SetFunctionInvoker wires the Functions backend so PutEvents invokes
// AzureFunction subscription destinations.
func (m *Mock) SetFunctionInvoker(i FunctionInvoker) {
	m.functions = i
}

// SetStorageQueueDeliverer wires the Azure Queue Storage backend so PutEvents
// delivers to StorageQueue subscription destinations.
func (m *Mock) SetStorageQueueDeliverer(d ServiceBusDeliverer) {
	m.storageQueue = d
}

func (m *Mock) emitMetric(topicName string, metrics map[string]float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	data := make([]mondriver.MetricDatum, 0, len(metrics))

	for name, value := range metrics {
		data = append(data, mondriver.MetricDatum{
			Namespace:  "Microsoft.EventGrid/topics",
			MetricName: name,
			Value:      value,
			Unit:       "Count", // every metric here is a Count in Azure Monitor
			Dimensions: map[string]string{"topicName": topicName},
			Timestamp:  now,
		})
	}

	_ = m.monitoring.PutMetricData(context.Background(), data)
}

// New creates a new Event Grid mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		buses:       memstore.New[*busData](),
		systemBuses: memstore.New[*busData](),
		namespaces:  newNamespaceStore(),
		opts:        opts,
		httpClient:  outbound.New(webhookDeliveryTimeout),
		deliveries:  lifecycle.NewPool(opts, "eventgrid delivery", maxDeliveries, lifecycle.DefaultQueue),
	}
}

// EnsureSystemDeliveryBus makes sure an isolated system-topic delivery bus with
// the given name exists (no-op when it already does, or the name is empty). The
// wire handler calls this when a system topic is created so the source
// producer's PutEvents has a bus to match. The bus lives in systemBuses, so it
// never appears on, nor is clobbered by, the custom-topic surface.
func (m *Mock) EnsureSystemDeliveryBus(name string) {
	if name == "" || m.systemBuses.Has(name) {
		return
	}

	m.systemBuses.Set(name, &busData{
		info:   driver.EventBusInfo{Name: name, State: activeTopicState},
		rules:  memstore.New[*ruleData](),
		events: []driver.Event{},
	})
}

// PutSystemDeliveryRule registers (or replaces) a system-topic subscription as a
// delivery rule on its isolated bus, carrying the raw ARM EventSubscription
// properties (destination + filter) verbatim, mirroring PutRule for custom
// topics, but against systemBuses. Returns NotFound when the delivery bus was
// never provisioned.
func (m *Mock) PutSystemDeliveryRule(busName, ruleName, properties string) error {
	if ruleName == "" {
		return errors.New(errors.InvalidArgument, "subscription name is required")
	}

	bd, ok := m.systemBuses.Get(busName)
	if !ok {
		return errors.Newf(errors.NotFound, "system delivery bus %q not found", busName)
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

	return nil
}

// DeleteSystemDeliveryRule removes a system-topic subscription's delivery rule
// from its isolated bus. Idempotent: a missing bus or rule is not an error, so a
// deleted subscription (or system topic) stops delivery cleanly.
func (m *Mock) DeleteSystemDeliveryRule(busName, ruleName string) error {
	if bd, ok := m.systemBuses.Get(busName); ok {
		bd.rules.Delete(ruleName)
	}

	return nil
}

// lookupBus resolves the bus an event delivers through: a system-topic-sourced
// event (the producer stamps the source resource id on Topic) resolves against
// the isolated system delivery store; a custom-topic publish (Topic empty)
// resolves against the user-facing store. This routing keeps a same-named
// custom topic and system delivery bus from ever cross-delivering.
func (m *Mock) lookupBus(event *driver.Event) (*busData, bool) {
	return m.busStore(event).Get(event.EventBus)
}

func (m *Mock) busStore(event *driver.Event) *memstore.Store[*busData] {
	if event.Topic != "" {
		return m.systemBuses
	}

	return m.buses
}

// CreateEventBus creates a new Event Grid topic.
func (m *Mock) CreateEventBus(_ context.Context, cfg driver.EventBusConfig) (*driver.EventBusInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "topic name is required")
	}

	if m.buses.Has(cfg.Name) {
		return nil, errors.Newf(errors.AlreadyExists, "topic %q already exists", cfg.Name)
	}

	rg := cfg.Scope.ResourceGroup
	if rg == "" {
		rg = m.opts.Region
	}

	sub := cfg.Scope.Subscription
	if sub == "" {
		sub = m.opts.AccountID
	}

	topicID := idgen.AzureID(sub, rg, resourceProvider, resourceType, cfg.Name)

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	inputSchema := cfg.InputSchema
	if inputSchema == "" {
		inputSchema = defaultInputSchema
	}

	publicNetworkAccess := cfg.PublicNetworkAccess
	if publicNetworkAccess == "" {
		publicNetworkAccess = defaultPublicNetworkAccess
	}

	info := driver.EventBusInfo{
		Name:                cfg.Name,
		Scope:               cfg.Scope,
		ARN:                 topicID,
		State:               activeTopicState,
		CreatedAt:           m.opts.Clock.Now().UTC().Format(time.RFC3339),
		Tags:                tags,
		Region:              cfg.Region,
		InputSchema:         inputSchema,
		PublicNetworkAccess: publicNetworkAccess,
	}

	bd := &busData{
		info:   info,
		rules:  memstore.New[*ruleData](),
		events: []driver.Event{},
	}

	m.buses.Set(cfg.Name, bd)

	result := info

	return &result, nil
}

// DeleteEventBus deletes an Event Grid topic.
func (m *Mock) DeleteEventBus(_ context.Context, name string) error {
	if !m.buses.Delete(name) {
		return errors.Newf(errors.NotFound, "topic %q not found", name)
	}

	return nil
}

// PurgeResourceGroup deletes every custom topic, with its event subscriptions,
// created in subscription/resourceGroup. It backs the ARM resource-group delete
// cascade; an unscoped topic is never selected.
func (m *Mock) PurgeResourceGroup(_ context.Context, subscription, resourceGroup string) error {
	for name, bd := range m.buses.All() {
		if bd.info.Scope.InResourceGroup(subscription, resourceGroup) {
			m.buses.Delete(name)
		}
	}

	m.purgeNamespaces(subscription, resourceGroup)

	return nil
}

// GetEventBus retrieves information about an Event Grid topic.
func (m *Mock) GetEventBus(_ context.Context, name string) (*driver.EventBusInfo, error) {
	bd, ok := m.buses.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", name)
	}

	result := bd.info

	return &result, nil
}

// ListEventBuses lists all Event Grid topics.
func (m *Mock) ListEventBuses(_ context.Context, filter scope.Scope) ([]driver.EventBusInfo, error) {
	all := m.buses.SortedValues()

	buses := make([]driver.EventBusInfo, 0, len(all))
	for _, bd := range all {
		if !bd.info.Scope.Matches(filter) {
			continue
		}
		buses = append(buses, bd.info)
	}

	return buses, nil
}

// PutRule creates or updates an event subscription on a topic.
func (m *Mock) PutRule(_ context.Context, cfg *driver.RuleConfig) (*driver.Rule, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "subscription name is required")
	}

	busName := cfg.EventBus
	if busName == "" {
		return nil, errors.New(errors.InvalidArgument, "topic name is required")
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", busName)
	}

	state := cfg.State
	if state == "" {
		state = defaultRuleState
	}

	rule := driver.Rule{
		Name:         cfg.Name,
		EventBus:     busName,
		Description:  cfg.Description,
		EventPattern: cfg.EventPattern,
		State:        state,
		Targets:      []driver.Target{},
		CreatedAt:    m.opts.Clock.Now().UTC().Format(time.RFC3339),
	}

	if existing, exists := bd.rules.Get(cfg.Name); exists {
		rule.Targets = existing.rule.Targets
		rule.CreatedAt = existing.rule.CreatedAt
	}

	rd := &ruleData{
		rule:    rule,
		targets: memstore.New[driver.Target](),
		filter:  parseSubscriptionFilter(cfg.Description),
		dest:    parseSubscriptionDestination(cfg.Description),
	}

	for _, t := range rule.Targets {
		rd.targets.Set(t.ID, t)
	}

	bd.rules.Set(cfg.Name, rd)

	result := rule

	return &result, nil
}

// DeleteRule deletes an event subscription from a topic.
func (m *Mock) DeleteRule(_ context.Context, eventBus, ruleName string) error {
	if eventBus == "" {
		return errors.New(errors.InvalidArgument, "topic name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return errors.Newf(errors.NotFound, "topic %q not found", eventBus)
	}

	if !bd.rules.Delete(ruleName) {
		return errors.Newf(errors.NotFound, "subscription %q not found on topic %q", ruleName, eventBus)
	}

	return nil
}

// GetRule retrieves an event subscription from a topic.
func (m *Mock) GetRule(_ context.Context, eventBus, ruleName string) (*driver.Rule, error) {
	if eventBus == "" {
		return nil, errors.New(errors.InvalidArgument, "topic name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", eventBus)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "subscription %q not found on topic %q", ruleName, eventBus)
	}

	result := rd.rule

	return &result, nil
}

// ListRules lists all event subscriptions on a topic.
func (m *Mock) ListRules(_ context.Context, eventBus string) ([]driver.Rule, error) {
	if eventBus == "" {
		return nil, errors.New(errors.InvalidArgument, "topic name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", eventBus)
	}

	all := bd.rules.SortedValues()

	rules := make([]driver.Rule, 0, len(all))
	for _, rd := range all {
		rules = append(rules, rd.rule)
	}

	return rules, nil
}

// EnableRule enables an event subscription on a topic.
func (m *Mock) EnableRule(_ context.Context, eventBus, ruleName string) error {
	return m.setRuleState(eventBus, ruleName, defaultRuleState)
}

// DisableRule disables an event subscription on a topic.
func (m *Mock) DisableRule(_ context.Context, eventBus, ruleName string) error {
	return m.setRuleState(eventBus, ruleName, "DISABLED")
}

func (m *Mock) setRuleState(eventBus, ruleName, state string) error {
	if eventBus == "" {
		return errors.New(errors.InvalidArgument, "topic name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return errors.Newf(errors.NotFound, "topic %q not found", eventBus)
	}

	found, _ := bd.rules.Mutate(ruleName, func(p **ruleData) error {
		(*p).rule.State = state

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "subscription %q not found on topic %q", ruleName, eventBus)
	}

	return nil
}

// PutTargets adds targets to an event subscription.
func (m *Mock) PutTargets(_ context.Context, eventBus, ruleName string, targets []driver.Target) error {
	if eventBus == "" {
		return errors.New(errors.InvalidArgument, "topic name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return errors.Newf(errors.NotFound, "topic %q not found", eventBus)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return errors.Newf(errors.NotFound, "subscription %q not found on topic %q", ruleName, eventBus)
	}

	for _, t := range targets {
		rd.targets.Set(t.ID, t)
	}

	syncRuleTargets(bd, ruleName)

	return nil
}

// RemoveTargets removes targets from an event subscription.
func (m *Mock) RemoveTargets(_ context.Context, eventBus, ruleName string, targetIDs []string) error {
	if eventBus == "" {
		return errors.New(errors.InvalidArgument, "topic name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return errors.Newf(errors.NotFound, "topic %q not found", eventBus)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return errors.Newf(errors.NotFound, "subscription %q not found on topic %q", ruleName, eventBus)
	}

	for _, id := range targetIDs {
		rd.targets.Delete(id)
	}

	syncRuleTargets(bd, ruleName)

	return nil
}

// ListTargets lists all targets for an event subscription.
func (m *Mock) ListTargets(_ context.Context, eventBus, ruleName string) ([]driver.Target, error) {
	if eventBus == "" {
		return nil, errors.New(errors.InvalidArgument, "topic name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", eventBus)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "subscription %q not found on topic %q", ruleName, eventBus)
	}

	return targetsFromStore(rd.targets), nil
}

// PutEvents publishes events to Event Grid topics.
func (m *Mock) PutEvents(ctx context.Context, events []driver.Event) (*driver.PublishResult, error) {
	result := &driver.PublishResult{
		EventIDs: make([]string, 0, len(events)),
	}

	for i := range events {
		// Real Event Grid preserves the publisher-supplied event id end-to-end
		// (subscribers dedup on it); only synthesize one when the publisher
		// omitted it.
		if events[i].ID == "" {
			events[i].ID = generateEventID(&events[i], m.opts.Clock.Now())
		}

		if events[i].Time.IsZero() {
			events[i].Time = m.opts.Clock.Now()
		}

		busName := events[i].EventBus
		if busName == "" {
			result.FailCount++

			continue
		}

		bd, ok := m.lookupBus(&events[i])
		if !ok {
			result.FailCount++

			continue
		}

		m.storeEvent(&events[i])

		matched := m.matchedRuleData(bd, &events[i])
		m.deliverToTargets(ctx, matched, &events[i], bd.info.ARN)

		m.emitMetric(busName, map[string]float64{
			"PublishedEvents": 1, "MatchedEvents": float64(len(matched)),
		})

		result.SuccessCount++
		result.EventIDs = append(result.EventIDs, events[i].ID)
	}

	return result, nil
}

// GetEventHistory retrieves event history for a topic.
func (m *Mock) GetEventHistory(_ context.Context, eventBus string, limit int) ([]driver.Event, error) {
	if eventBus == "" {
		return nil, errors.New(errors.InvalidArgument, "topic name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", eventBus)
	}

	history := bd.events
	if limit > 0 && limit < len(history) {
		history = history[len(history)-limit:]
	}

	result := make([]driver.Event, len(history))
	copy(result, history)

	return result, nil
}

func (m *Mock) storeEvent(event *driver.Event) {
	_, _ = m.busStore(event).Mutate(event.EventBus, func(p **busData) error {
		bd := *p

		bd.events = append(bd.events, *event)
		if len(bd.events) > maxEventHistory {
			bd.events = bd.events[len(bd.events)-maxEventHistory:]
		}

		return nil
	})
}

// syncRuleTargets copies a rule's target store into the rule it reports.
func syncRuleTargets(bd *busData, ruleName string) {
	_, _ = bd.rules.Mutate(ruleName, func(p **ruleData) error {
		(*p).rule.Targets = targetsFromStore((*p).targets)

		return nil
	})
}

func targetsFromStore(store *memstore.Store[driver.Target]) []driver.Target {
	all := store.All()

	targets := make([]driver.Target, 0, len(all))
	for _, t := range all {
		targets = append(targets, t)
	}

	return targets
}

func generateEventID(event *driver.Event, now time.Time) string {
	data := fmt.Sprintf("%s:%s:%s:%s:%d", event.Source, event.DetailType, event.Detail, event.EventBus, now.UnixNano())
	hash := sha256.Sum256([]byte(data))

	return fmt.Sprintf("%x", hash[:16])
}

func matchesPattern(event *driver.Event, pattern string) bool {
	if pattern == "" {
		return true
	}

	var p map[string]any
	if err := json.Unmarshal([]byte(pattern), &p); err != nil {
		return false
	}

	if sources, ok := p["source"]; ok {
		if !matchesField(event.Source, sources) {
			return false
		}
	}

	if detailTypes, ok := p["detail-type"]; ok {
		if !matchesField(event.DetailType, detailTypes) {
			return false
		}
	}

	return true
}

func matchesField(value string, allowed any) bool {
	arr, ok := allowed.([]any)
	if !ok {
		return false
	}

	for _, v := range arr {
		if fmt.Sprintf("%v", v) == value {
			return true
		}
	}

	return false
}

// UpdateEventBus replaces the mutable fields of an existing topic, using ARM
// CreateOrUpdate-on-existing semantics (tags come from the request; identity
// and CreatedAt are preserved).
func (m *Mock) UpdateEventBus(_ context.Context, cfg driver.EventBusConfig) (*driver.EventBusInfo, error) {
	return m.editBus(cfg.Name, func(info *driver.EventBusInfo) {
		if cfg.Tags != nil {
			info.Tags = maps.Clone(cfg.Tags)
		}

		if !cfg.Scope.IsZero() {
			info.Scope = cfg.Scope
		}

		if cfg.Region != "" {
			info.Region = cfg.Region
		}

		// InputSchema is immutable after creation, so it is intentionally not
		// updated here; PublicNetworkAccess is mutable and applied when supplied.
		if cfg.PublicNetworkAccess != "" {
			info.PublicNetworkAccess = cfg.PublicNetworkAccess
		}
	})
}

// SetEventBusTags replaces a topic's tag set outright, including to empty.
// It exists because EventBusConfig.Tags cannot carry the distinction the
// wire layer needs for Topics.Update's resource-level tag PATCH: a nil map
// there means both "no tags" and "caller supplied {}", so UpdateEventBus's
// cfg.Tags != nil gate would silently no-op an explicit wipe to empty. This
// is an Azure-specific capability (server/azure/eventgrid type-asserts for
// it), not part of the shared driver.EventBus contract used by AWS/GCP.
func (m *Mock) SetEventBusTags(_ context.Context, name string, tags map[string]string) (*driver.EventBusInfo, error) {
	return m.editBus(name, func(info *driver.EventBusInfo) { info.Tags = maps.Clone(tags) })
}

// editBus changes a topic's record and returns a copy of the result.
func (m *Mock) editBus(name string, fn func(info *driver.EventBusInfo)) (*driver.EventBusInfo, error) {
	var result driver.EventBusInfo

	found, _ := m.buses.Mutate(name, func(p **busData) error {
		fn(&(*p).info)
		result = (*p).Clone().info

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", name)
	}

	return &result, nil
}

// MatchedRules returns the subscriptions on the event's own topic that match
// it (exported for testing). Scoped to event.EventBus so a rule on one topic
// never counts as matched for an event published to a different topic.
func (m *Mock) MatchedRules(event *driver.Event) []driver.Rule {
	bd, ok := m.lookupBus(event)
	if !ok {
		return nil
	}

	rds := m.matchedRuleData(bd, event)

	matched := make([]driver.Rule, 0, len(rds))
	for _, rd := range rds {
		matched = append(matched, rd.rule)
	}

	return matched
}

// matchedRuleData returns the enabled subscriptions on bd (the event's own
// topic) whose event pattern and Event Grid filter (subject prefix/suffix,
// included event types, advanced filters) both match event.
func (*Mock) matchedRuleData(bd *busData, event *driver.Event) []*ruleData {
	var matched []*ruleData

	for _, rd := range bd.rules.All() {
		if rd.rule.State != defaultRuleState {
			continue
		}

		if !matchesPattern(event, rd.rule.EventPattern) {
			continue
		}

		if !rd.filter.matches(event) {
			continue
		}

		matched = append(matched, rd)
	}

	return matched
}
