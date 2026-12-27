// Package monitor provides an in-memory mock implementation of Azure Monitor.
package monitor

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// historyStateUpdate is the HistoryItemType stamped on a recorded state change.
const historyStateUpdate = "StateUpdate"

// Compile-time check that Mock implements driver.Monitoring.
var _ driver.Monitoring = (*Mock)(nil)

// alarmData holds the internal state of an Azure Monitor alert rule.
type alarmData struct {
	Name                    string
	Namespace               string
	MetricName              string
	Dimensions              map[string]string
	ComparisonOperator      string
	Threshold               float64
	Period                  int
	EvaluationPeriods       int
	DatapointsToAlarm       int
	Stat                    string
	ExtendedStatistic       string
	Unit                    string
	TreatMissingData        string
	State                   string
	StateReason             string
	StateUpdatedTimestamp   time.Time
	AlarmActions            []string
	OKActions               []string
	InsufficientDataActions []string
	// StateTransitionedTimestamp is when State last changed.
	StateTransitionedTimestamp time.Time
	// LastEvaluatedAt is when the alarm was last evaluated or had its state
	// set. The next lazy evaluation is due one EvaluationInterval later.
	LastEvaluatedAt time.Time
	// Criteria is set on an alert with more than one allOf criterion. Each is
	// evaluated on its own and the alert fires only when all are breached.
	Criteria []alarmCriterion

	// EvaluateLowSampleCountPercentile and EvaluationWindow are stored so the
	// portable API round-trips them. They do not change evaluation here.
	EvaluateLowSampleCountPercentile string
	EvaluationWindow                 *driver.EvaluationWindow
}

// alarmCriterion is one metric condition of a multi-criteria alert. State is
// the criterion's last evaluated state.
type alarmCriterion struct {
	Namespace          string
	MetricName         string
	Dimensions         map[string]string
	ComparisonOperator string
	Threshold          float64
	Stat               string
	State              string
}

// Mock is an in-memory mock implementation of the Azure Monitor service.
type Mock struct {
	// alarmMu guards every alarm field and is taken before mu. Notifications
	// are delivered only after both are released.
	alarmMu          sync.Mutex
	mu               sync.RWMutex
	metrics          *metricstore.Store
	alarms           *memstore.Store[*alarmData]
	channels         *memstore.Store[*driver.NotificationChannelInfo]
	actionGroups     *memstore.Store[*actionGroupData]
	deliveries       []ActionGroupDelivery
	webhookDeliverer WebhookDeliverer
	history          []driver.AlarmHistoryEntry
	activityMu       sync.Mutex
	activityLog      []driver.ActivityLogEvent
	resourceEvents   ebdriver.EventGridResourceEvents
	opts             *config.Options
	// webhooks runs the webhook deliveries; Close and Restore stop them.
	webhooks *lifecycle.Pool
}

// New creates a new Azure Monitor mock with the given configuration options.
// It installs a real-HTTP webhook deliverer by default so an alert breach that
// fires an action group with webhook receivers actually POSTs to them in
// production (as eventgrid.New does). Tests may swap
// it via SetWebhookDeliverer.
func New(opts *config.Options) *Mock {
	return &Mock{
		metrics:          metricstore.New(opts.Clock, metricstore.AzureMonitorPolicy()),
		alarms:           memstore.New[*alarmData](),
		channels:         memstore.New[*driver.NotificationChannelInfo](),
		actionGroups:     memstore.New[*actionGroupData](),
		webhookDeliverer: newHTTPWebhookDeliverer(),
		webhooks:         lifecycle.NewPool(opts, "monitor action group webhook", maxDeliveries, lifecycle.DefaultQueue),
		opts:             opts,
	}
}

// Clock exposes the injected clock so the wire layer reads query windows from
// the same clock that stamps datapoints.
func (m *Mock) Clock() config.Clock {
	if m.opts == nil || m.opts.Clock == nil {
		return config.RealClock{}
	}

	return m.opts.Clock
}

// appendHistory records one alert rule state transition in the history log.
func (m *Mock) appendHistory(name, oldState, newState, reason string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.history = append(m.history, driver.AlarmHistoryEntry{
		AlarmName:       name,
		Timestamp:       now,
		OldState:        oldState,
		NewState:        newState,
		HistoryItemType: historyStateUpdate,
		Reason:          fmt.Sprintf("Transition from %s to %s: %s", oldState, newState, reason),
	})
}

// CreateAlarm creates or updates a metric alert rule with the given configuration.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateAlarm(_ context.Context, cfg driver.AlarmConfig) error {
	return m.createAlarm(&cfg, nil)
}

// CreateAlarmAllOf creates or replaces an alert with several criteria, as a
// metric alert with more than one allOf entry. The first config names the
// alert and carries its actions and window. Microsoft Learn ("Types of Azure
// Monitor alerts") says the rule "fires an alert when all conditions are met"
// and resolves when at least one is no longer true.
func (m *Mock) CreateAlarmAllOf(_ context.Context, cfgs []driver.AlarmConfig) error {
	if len(cfgs) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "at least one criterion is required")
	}

	if len(cfgs) == 1 {
		return m.createAlarm(&cfgs[0], nil)
	}

	criteria := make([]alarmCriterion, 0, len(cfgs))

	for i := range cfgs {
		c := &cfgs[i]
		criteria = append(criteria, alarmCriterion{
			Namespace:          c.Namespace,
			MetricName:         c.MetricName,
			Dimensions:         copyStringMap(c.Dimensions),
			ComparisonOperator: c.ComparisonOperator,
			Threshold:          c.Threshold,
			Stat:               c.Stat,
			State:              alarmeval.StateInsufficientData,
		})
	}

	return m.createAlarm(&cfgs[0], criteria)
}

func copyStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

func (m *Mock) createAlarm(cfg *driver.AlarmConfig, criteria []alarmCriterion) error {
	if cfg.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "alarm name is required")
	}

	now := m.opts.Clock.Now()

	alarm := &alarmData{
		Name:                       cfg.Name,
		Namespace:                  cfg.Namespace,
		MetricName:                 cfg.MetricName,
		Dimensions:                 copyStringMap(cfg.Dimensions),
		ComparisonOperator:         cfg.ComparisonOperator,
		Threshold:                  cfg.Threshold,
		Period:                     cfg.Period,
		EvaluationPeriods:          cfg.EvaluationPeriods,
		DatapointsToAlarm:          cfg.DatapointsToAlarm,
		Stat:                       cfg.Stat,
		ExtendedStatistic:          cfg.ExtendedStatistic,
		Unit:                       cfg.Unit,
		TreatMissingData:           cfg.TreatMissingData,
		State:                      alarmeval.StateInsufficientData,
		StateUpdatedTimestamp:      now,
		StateTransitionedTimestamp: now,
		AlarmActions:               append([]string{}, cfg.AlarmActions...),
		OKActions:                  append([]string{}, cfg.OKActions...),
		InsufficientDataActions:    append([]string{}, cfg.InsufficientDataActions...),
		Criteria:                   criteria,

		EvaluateLowSampleCountPercentile: cfg.EvaluateLowSampleCountPercentile,
		EvaluationWindow:                 copyWindow(cfg.EvaluationWindow),
	}

	m.alarmMu.Lock()
	fire := m.evaluateLocked(alarm, now)

	if old, ok := m.alarms.Get(cfg.Name); ok {
		m.metrics.Unwatch(cfg.Name, alarmMetrics(old))
	}

	m.alarms.Set(cfg.Name, alarm)
	m.metrics.Watch(cfg.Name, alarmMetrics(alarm))
	m.alarmMu.Unlock()

	m.deliver([]*alertFire{fire})

	return nil
}

// DeleteAlarm deletes the metric alert rule with the given name.
func (m *Mock) DeleteAlarm(_ context.Context, name string) error {
	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	a, ok := m.alarms.Get(name)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "alarm %q not found", name)
	}

	m.metrics.Unwatch(name, alarmMetrics(a))
	m.alarms.Delete(name)

	return nil
}

// DescribeAlarms returns alarms matching the given names, or all alarms if names is empty.
func (m *Mock) DescribeAlarms(_ context.Context, names []string) ([]driver.AlarmInfo, error) {
	m.evaluateDue(m.opts.Clock.Now())

	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	if len(names) == 0 {
		all := m.alarms.All()
		result := make([]driver.AlarmInfo, 0, len(all))

		for _, a := range all {
			result = append(result, toAlarmInfo(a))
		}

		return result, nil
	}

	result := make([]driver.AlarmInfo, 0, len(names))

	for _, name := range names {
		a, ok := m.alarms.Get(name)
		if !ok {
			continue
		}

		result = append(result, toAlarmInfo(a))
	}

	return result, nil
}

// SetAlarmState manually sets the state of a metric alert rule. Like a
// metric-driven transition, a state change records a history entry.
func (m *Mock) SetAlarmState(_ context.Context, name, state, reason string) error {
	if !alarmeval.ValidState(state) {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid alarm state %q: must be OK, ALARM or INSUFFICIENT_DATA", state)
	}

	now := m.opts.Clock.Now()

	m.alarmMu.Lock()

	var fire *alertFire

	found, _ := m.alarms.Mutate(name, func(p **alarmData) error {
		// The forced state holds for one evaluation interval.
		(*p).LastEvaluatedAt = now
		fire = m.transitionLocked(*p, state, reason, now)
		(*p).StateReason = reason

		return nil
	})

	m.alarmMu.Unlock()

	if !found {
		return cerrors.Newf(cerrors.NotFound, "alarm %q not found", name)
	}

	m.deliver([]*alertFire{fire})

	return nil
}

// CreateNotificationChannel creates a new notification channel (action group) and returns its info.
func (m *Mock) CreateNotificationChannel(
	_ context.Context, cfg driver.NotificationChannelConfig,
) (*driver.NotificationChannelInfo, error) {
	if cfg.Name == "" {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "channel name is required")
	}

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	ch := &driver.NotificationChannelInfo{
		ID:       idgen.GenerateID("chan-"),
		Name:     cfg.Name,
		Type:     cfg.Type,
		Endpoint: cfg.Endpoint,
		Tags:     tags,
	}

	m.channels.Set(ch.ID, ch)

	return ch, nil
}

// DeleteNotificationChannel deletes the notification channel (action group) with the given ID.
func (m *Mock) DeleteNotificationChannel(_ context.Context, id string) error {
	if !m.channels.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "notification channel %q not found", id)
	}

	return nil
}

// GetNotificationChannel returns the notification channel (action group) with the given ID.
func (m *Mock) GetNotificationChannel(_ context.Context, id string) (*driver.NotificationChannelInfo, error) {
	ch, ok := m.channels.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "notification channel %q not found", id)
	}

	return ch, nil
}

// ListNotificationChannels returns all notification channels (action groups).
func (m *Mock) ListNotificationChannels(_ context.Context) ([]driver.NotificationChannelInfo, error) {
	all := m.channels.All()
	result := make([]driver.NotificationChannelInfo, 0, len(all))

	for _, ch := range all {
		result = append(result, *ch)
	}

	return result, nil
}

// GetAlarmHistory returns an alert rule's history entries newest-first (matching
// CloudWatch's default TimestampDescending order); when limit > 0 it keeps the
// newest limit entries.
func (m *Mock) GetAlarmHistory(_ context.Context, alarmName string, limit int) ([]driver.AlarmHistoryEntry, error) {
	m.evaluateDue(m.opts.Clock.Now())

	m.mu.RLock()
	defer m.mu.RUnlock()

	var filtered []driver.AlarmHistoryEntry

	for i := len(m.history) - 1; i >= 0; i-- {
		if m.history[i].AlarmName == alarmName {
			filtered = append(filtered, m.history[i])
		}
	}

	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}

	return filtered, nil
}

func toAlarmInfo(a *alarmData) driver.AlarmInfo {
	dims := make(map[string]string, len(a.Dimensions))
	for k, v := range a.Dimensions {
		dims[k] = v
	}

	return driver.AlarmInfo{
		Name:                       a.Name,
		Namespace:                  a.Namespace,
		MetricName:                 a.MetricName,
		State:                      a.State,
		ComparisonOperator:         a.ComparisonOperator,
		Threshold:                  a.Threshold,
		StateReason:                a.StateReason,
		StateUpdatedTimestamp:      a.StateUpdatedTimestamp,
		StateTransitionedTimestamp: a.StateTransitionedTimestamp,
		Period:                     a.Period,
		EvaluationPeriods:          a.EvaluationPeriods,
		DatapointsToAlarm:          a.DatapointsToAlarm,
		Statistic:                  a.Stat,
		ExtendedStatistic:          a.ExtendedStatistic,
		Unit:                       a.Unit,
		TreatMissingData:           a.TreatMissingData,
		AlarmActions:               append([]string{}, a.AlarmActions...),
		OKActions:                  append([]string{}, a.OKActions...),
		InsufficientDataActions:    append([]string{}, a.InsufficientDataActions...),
		Dimensions:                 dims,

		EvaluateLowSampleCountPercentile: a.EvaluateLowSampleCountPercentile,
		EvaluationWindow:                 copyWindow(a.EvaluationWindow),
	}
}

// copyWindow copies an evaluation window so callers cannot change the stored
// one.
func copyWindow(w *driver.EvaluationWindow) *driver.EvaluationWindow {
	if w == nil {
		return nil
	}

	c := *w

	return &c
}
