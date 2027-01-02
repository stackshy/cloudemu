// Package eventarc provides an in-memory mock implementation of GCP Eventarc.
package eventarc

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/outbound"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	maxEventHistory     = 1000
	defaultTriggerState = "ENABLED"
	activeChannelState  = "ACTIVE"
)

// Compile-time check that Mock implements driver.EventBus.
var _ driver.EventBus = (*Mock)(nil)

type ruleData struct {
	rule    driver.Rule
	targets *memstore.Store[driver.Target] //clonegen:share
}

type busData struct {
	info  driver.EventBusInfo
	rules *memstore.Store[*ruleData] //clonegen:share
	// events is append-only: a writer appends past the length every published
	// copy sees, so clones share the array.
	events []driver.Event //clonegen:share
}

// Mock is an in-memory mock implementation of GCP Eventarc.
type Mock struct {
	buses      *memstore.Store[*busData]
	opts       *config.Options
	monitoring mondriver.Monitoring
	functions  FunctionInvoker
	cloudRun   CloudRunInvoker
	transport  TransportPublisher
	httpClient outbound.Client
	// deliveries runs the HTTP endpoint deliveries of published events; Close
	// and Restore stop them.
	deliveries *lifecycle.Pool

	// resMu makes the check-then-write of a resource atomic.
	resMu     sync.Mutex
	resources *memstore.Store[*driver.EventarcResource]

	writes *memstore.Counter // of the whole state, for Generation
	// projectID finds the project a project number names.
	projectID func(number string) (string, bool)
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// SetFunctionInvoker wires the Cloud Functions backend so a matching PutEvents
// invokes every trigger whose destination is a Cloud Function. Nil (the default)
// leaves Cloud Function delivery a graceful no-op.
func (m *Mock) SetFunctionInvoker(fi FunctionInvoker) {
	m.functions = fi
}

// SetCloudRunInvoker wires the Cloud Run backend so a matching event invokes
// every trigger whose destination is a Cloud Run service. Nil (the default)
// leaves Cloud Run delivery a graceful no-op.
func (m *Mock) SetCloudRunInvoker(r CloudRunInvoker) {
	m.cloudRun = r
}

func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{
		{
			Namespace:  "eventarc.googleapis.com",
			MetricName: metricName,
			Value:      value,
			Unit:       "1", // every metric here is a count, unit "1" in Cloud Monitoring
			Dimensions: dims,
			Timestamp:  m.opts.Clock.Now(),
		},
	})
}

// New creates a new Eventarc mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:     writes,
		buses:      memstore.New[*busData](counted),
		resources:  memstore.New[*driver.EventarcResource](counted),
		opts:       opts,
		httpClient: outbound.New(deliveryTimeout),
		deliveries: lifecycle.NewPool(opts, "eventarc delivery", maxDeliveries, lifecycle.DefaultQueue),
	}
}

// CreateEventBus creates a new Eventarc channel.
func (m *Mock) CreateEventBus(_ context.Context, cfg driver.EventBusConfig) (*driver.EventBusInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "channel name is required")
	}

	channelID := fmt.Sprintf(
		"projects/%s/locations/%s/channels/%s",
		m.opts.ProjectID, m.opts.Region, cfg.Name,
	)

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	info := driver.EventBusInfo{
		Name:      cfg.Name,
		Scope:     cfg.Scope,
		ARN:       channelID,
		State:     activeChannelState,
		CreatedAt: m.opts.Clock.Now().UTC().Format(time.RFC3339),
		Tags:      tags,
	}

	bd := &busData{
		info:   info,
		rules:  memstore.New[*ruleData](memstore.WithCounter(m.writes)),
		events: []driver.Event{},
	}

	if !m.buses.SetIfAbsent(cfg.Name, bd) {
		return nil, errors.Newf(errors.AlreadyExists, "channel %q already exists", cfg.Name)
	}

	result := info

	return &result, nil
}

// DeleteEventBus deletes an Eventarc channel.
func (m *Mock) DeleteEventBus(_ context.Context, name string) error {
	if !m.buses.Delete(name) {
		return errors.Newf(errors.NotFound, "channel %q not found", name)
	}

	return nil
}

// GetEventBus retrieves information about an Eventarc channel.
func (m *Mock) GetEventBus(_ context.Context, name string) (*driver.EventBusInfo, error) {
	bd, ok := m.buses.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "channel %q not found", name)
	}

	result := bd.info

	return &result, nil
}

// ListEventBuses lists all Eventarc channels.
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

// PutRule creates or updates a trigger on a channel.
func (m *Mock) PutRule(_ context.Context, cfg *driver.RuleConfig) (*driver.Rule, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "trigger name is required")
	}

	busName := cfg.EventBus
	if busName == "" {
		return nil, errors.New(errors.InvalidArgument, "channel name is required")
	}

	bd, ok := m.buses.Get(busName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "channel %q not found", busName)
	}

	state := cfg.State
	if state == "" {
		state = defaultTriggerState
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
		targets: memstore.New[driver.Target](memstore.WithCounter(m.writes)),
	}

	for _, t := range rule.Targets {
		rd.targets.Set(t.ID, t)
	}

	bd.rules.Set(cfg.Name, rd)

	result := rule

	return &result, nil
}

// CreateEventarcTrigger stores a new trigger in one step, so its name is taken
// before the transport is created, and drops it again when that fails.
//
//cloudemu:operation lro
func (m *Mock) CreateEventarcTrigger(ctx context.Context, cfg *driver.EventarcTriggerConfig) (*driver.Rule, error) {
	if cfg.Rule.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "trigger name is required")
	}

	bd, ok := m.buses.Get(cfg.Rule.EventBus)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "channel %q not found", cfg.Rule.EventBus)
	}

	state := cfg.Rule.State
	if state == "" {
		state = defaultTriggerState
	}

	if err := m.checkRunDestination(ctx, cmp.Or(cfg.Ref.Project, m.busProject(bd)), cfg.Targets, nil); err != nil {
		return nil, err
	}

	rd := &ruleData{
		rule: driver.Rule{
			Name:         cfg.Rule.Name,
			EventBus:     cfg.Rule.EventBus,
			Description:  cfg.Rule.Description,
			EventPattern: cfg.Rule.EventPattern,
			State:        state,
			CreatedAt:    m.opts.Clock.Now().UTC().Format(time.RFC3339),
		},
		targets: memstore.New[driver.Target](memstore.WithCounter(m.writes)),
	}

	for i := range cfg.Targets {
		rd.targets.Set(cfg.Targets[i].ID, cfg.Targets[i])
	}

	rd.rule.Targets = targetsFromStore(rd.targets)

	if !bd.rules.SetIfAbsent(cfg.Rule.Name, rd) {
		return nil, errors.Newf(errors.AlreadyExists, "trigger %q already exists on channel %q", cfg.Rule.Name, cfg.Rule.EventBus)
	}

	if cfg.Transport != nil {
		lifecycle.Defer(ctx, func(ctx context.Context) {
			if cfg.Transport(ctx) != nil {
				removeRule(bd, rd)
			}
		})
	}

	out := rd.rule

	return &out, nil
}

// removeRule removes rd unless another create or an update stored a newer one
// under its name.
func removeRule(bd *busData, rd *ruleData) {
	_, _ = bd.rules.DeleteWhere(func(_ string, cur *ruleData) (bool, error) { return cur == rd, nil })
}

// DeleteRule deletes a trigger from a channel.
func (m *Mock) DeleteRule(_ context.Context, eventBus, ruleName string) error {
	if eventBus == "" {
		return errors.New(errors.InvalidArgument, "channel name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return errors.Newf(errors.NotFound, "channel %q not found", eventBus)
	}

	if !bd.rules.Delete(ruleName) {
		return errors.Newf(errors.NotFound, "trigger %q not found on channel %q", ruleName, eventBus)
	}

	return nil
}

// GetRule retrieves a trigger from a channel.
func (m *Mock) GetRule(_ context.Context, eventBus, ruleName string) (*driver.Rule, error) {
	if eventBus == "" {
		return nil, errors.New(errors.InvalidArgument, "channel name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "channel %q not found", eventBus)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "trigger %q not found on channel %q", ruleName, eventBus)
	}

	result := rd.rule

	return &result, nil
}

// ListRules lists all triggers on a channel.
func (m *Mock) ListRules(_ context.Context, eventBus string) ([]driver.Rule, error) {
	if eventBus == "" {
		return nil, errors.New(errors.InvalidArgument, "channel name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "channel %q not found", eventBus)
	}

	all := bd.rules.SortedValues()

	rules := make([]driver.Rule, 0, len(all))
	for _, rd := range all {
		rules = append(rules, rd.rule)
	}

	return rules, nil
}

// EnableRule enables a trigger on a channel.
func (m *Mock) EnableRule(_ context.Context, eventBus, ruleName string) error {
	return m.setRuleState(eventBus, ruleName, defaultTriggerState)
}

// DisableRule disables a trigger on a channel.
func (m *Mock) DisableRule(_ context.Context, eventBus, ruleName string) error {
	return m.setRuleState(eventBus, ruleName, "DISABLED")
}

func (m *Mock) setRuleState(eventBus, ruleName, state string) error {
	if eventBus == "" {
		return errors.New(errors.InvalidArgument, "channel name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return errors.Newf(errors.NotFound, "channel %q not found", eventBus)
	}

	found, _ := bd.rules.Mutate(ruleName, func(p **ruleData) error {
		(*p).rule.State = state

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "trigger %q not found on channel %q", ruleName, eventBus)
	}

	return nil
}

// PutTargets adds targets to a trigger.
func (m *Mock) PutTargets(_ context.Context, eventBus, ruleName string, targets []driver.Target) error {
	if eventBus == "" {
		return errors.New(errors.InvalidArgument, "channel name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return errors.Newf(errors.NotFound, "channel %q not found", eventBus)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return errors.Newf(errors.NotFound, "trigger %q not found on channel %q", ruleName, eventBus)
	}

	for _, t := range targets {
		rd.targets.Set(t.ID, t)
	}

	syncRuleTargets(bd, ruleName)

	return nil
}

// RemoveTargets removes targets from a trigger.
func (m *Mock) RemoveTargets(_ context.Context, eventBus, ruleName string, targetIDs []string) error {
	if eventBus == "" {
		return errors.New(errors.InvalidArgument, "channel name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return errors.Newf(errors.NotFound, "channel %q not found", eventBus)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return errors.Newf(errors.NotFound, "trigger %q not found on channel %q", ruleName, eventBus)
	}

	for _, id := range targetIDs {
		rd.targets.Delete(id)
	}

	syncRuleTargets(bd, ruleName)

	return nil
}

// ListTargets lists all targets for a trigger.
func (m *Mock) ListTargets(_ context.Context, eventBus, ruleName string) ([]driver.Target, error) {
	if eventBus == "" {
		return nil, errors.New(errors.InvalidArgument, "channel name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "channel %q not found", eventBus)
	}

	rd, ok := bd.rules.Get(ruleName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "trigger %q not found on channel %q", ruleName, eventBus)
	}

	return targetsFromStore(rd.targets), nil
}

// PutEvents publishes events to Eventarc channels.
func (m *Mock) PutEvents(ctx context.Context, events []driver.Event) (*driver.PublishResult, error) {
	result := &driver.PublishResult{
		EventIDs: make([]string, 0, len(events)),
	}

	for i := range events {
		eventID := generateEventID(&events[i], m.opts.Clock.Now())
		events[i].ID = eventID

		if events[i].Time.IsZero() {
			events[i].Time = m.opts.Clock.Now()
		}

		busName := events[i].EventBus
		if busName == "" {
			result.FailCount++

			continue
		}

		bd, ok := m.buses.Get(busName)
		if !ok {
			result.FailCount++

			continue
		}

		m.storeEvent(busName, &events[i])
		m.dispatchEvent(ctx, bd, &events[i])

		result.SuccessCount++
		result.EventIDs = append(result.EventIDs, eventID)
	}

	m.emitEventMetrics(ctx, events)

	return result, nil
}

func (m *Mock) emitEventMetrics(ctx context.Context, events []driver.Event) {
	channelCounts := make(map[string]int)

	for i := range events {
		if events[i].ID != "" && events[i].EventBus != "" {
			channelCounts[events[i].EventBus]++
		}
	}

	for channel, count := range channelCounts {
		dims := map[string]string{metricDimChannel: channel}
		m.emitMetric(ctx, metricEventCount, float64(count), dims)

		matchedCount := m.countMatchedEvents(events, channel)
		m.emitMetric(ctx, "matched_event_count", float64(matchedCount), dims)
	}
}

func (m *Mock) countMatchedEvents(events []driver.Event, channel string) int {
	matchedCount := 0

	for i := range events {
		if events[i].EventBus != channel || events[i].ID == "" {
			continue
		}

		if len(m.MatchedRules(&events[i])) > 0 {
			matchedCount++
		}
	}

	return matchedCount
}

// GetEventHistory retrieves event history for a channel.
func (m *Mock) GetEventHistory(_ context.Context, eventBus string, limit int) ([]driver.Event, error) {
	if eventBus == "" {
		return nil, errors.New(errors.InvalidArgument, "channel name is required")
	}

	bd, ok := m.buses.Get(eventBus)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "channel %q not found", eventBus)
	}

	history := bd.events
	if limit > 0 && limit < len(history) {
		history = history[len(history)-limit:]
	}

	result := make([]driver.Event, len(history))
	copy(result, history)

	return result, nil
}

func (m *Mock) storeEvent(busName string, event *driver.Event) {
	_, _ = m.buses.Mutate(busName, func(p **busData) error {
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

// UpdateEventBus replaces the mutable fields of an existing channel, using ARM
// CreateOrUpdate-on-existing semantics (tags come from the request; identity
// and CreatedAt are preserved).
func (m *Mock) UpdateEventBus(_ context.Context, cfg driver.EventBusConfig) (*driver.EventBusInfo, error) {
	var result driver.EventBusInfo

	found, _ := m.buses.Mutate(cfg.Name, func(p **busData) error {
		bd := *p

		if cfg.Tags != nil {
			bd.info.Tags = maps.Clone(cfg.Tags)
		}

		if !cfg.Scope.IsZero() {
			bd.info.Scope = cfg.Scope
		}

		result = bd.Clone().info

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "channel %q not found", cfg.Name)
	}

	return &result, nil
}

// MatchedRules returns all triggers that match the given event (exported for testing).
func (m *Mock) MatchedRules(event *driver.Event) []driver.Rule {
	var matched []driver.Rule

	all := m.buses.All()
	for _, bd := range all {
		rules := bd.rules.All()
		for _, rd := range rules {
			if rd.rule.State != defaultTriggerState {
				continue
			}

			if matchesPattern(event, rd.rule.EventPattern) {
				matched = append(matched, rd.rule)
			}
		}
	}

	return matched
}
