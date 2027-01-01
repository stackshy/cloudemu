// Package monitoring provides an in-memory mock implementation of GCP Cloud Monitoring.
package monitoring

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// historyStateUpdate is the HistoryItemType stamped on a recorded state change.
const historyStateUpdate = "StateUpdate"

// Compile-time check that Mock implements driver.Monitoring.
var _ driver.Monitoring = (*Mock)(nil)

// alarmData holds internal state for a single alarm (alert policy).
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

	// EvaluateLowSampleCountPercentile and EvaluationWindow are stored so the
	// portable API round-trips them. They do not change evaluation here.
	EvaluateLowSampleCountPercentile string
	EvaluationWindow                 *driver.EvaluationWindow

	// Policy is the resource name of the alert policy made through the Cloud
	// Monitoring API that the alarm follows, and Incidents its open incidents.
	Policy    string
	Incidents []incident
}

// Mock is an in-memory mock implementation of the GCP Cloud Monitoring service.
type Mock struct {
	// alarmMu guards every alarm field and is taken before mu. Notifications
	// are delivered only after both are released.
	alarmMu  sync.Mutex
	mu       sync.RWMutex
	metrics  *metricstore.Store
	alarms   *memstore.Store[*alarmData]
	channels *memstore.Store[*driver.NotificationChannelInfo]
	// gcpMu makes each Cloud Monitoring resource or time series change atomic.
	// It is never held while notifications are delivered.
	gcpMu     sync.Mutex
	resources *memstore.Store[*resource]
	history   []driver.AlarmHistoryEntry
	opts      *config.Options
	// projectID finds the project a project number names.
	projectID        func(number string) (string, bool)
	webhookDeliverer WebhookDeliverer
	pubsubPublisher  PubSubPublisher
	// webhooks runs the webhook deliveries; Close and Restore stop them.
	webhooks *lifecycle.Pool
}

// New creates a new Cloud Monitoring mock with the given configuration options.
// It defaults webhookDeliverer to a real-HTTP deliverer so a breach targeting a
// webhook notification channel POSTs the incident in production without any
// wiring, mirroring azure/monitor.New.
func New(opts *config.Options) *Mock {
	return &Mock{
		metrics:          metricstore.New(opts.Clock, metricstore.CloudMonitoringPolicy()),
		alarms:           memstore.New[*alarmData](),
		channels:         memstore.New[*driver.NotificationChannelInfo](),
		resources:        memstore.New[*resource](),
		opts:             opts,
		webhookDeliverer: newHTTPWebhookDeliverer(),
		webhooks:         lifecycle.NewPool(opts, "monitoring incident webhook", maxDeliveries, lifecycle.DefaultQueue),
	}
}

// appendHistory records one alert policy state transition in the history log.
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

// CreateAlarm creates or updates an alert policy with the given configuration.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateAlarm(ctx context.Context, cfg driver.AlarmConfig) error {
	fires, err := m.putAlarm(cfg, "")
	if err != nil {
		return err
	}

	m.deliver(ctx, fires)

	return nil
}

// putAlarm stores and evaluates an alarm, leaving delivery to the caller. policy
// names the stored alert policy the alarm follows, or is empty.
//
//nolint:gocritic // hugeParam: takes CreateAlarm's config unchanged.
func (m *Mock) putAlarm(cfg driver.AlarmConfig, policy string) ([]*incidentFire, error) {
	if cfg.Name == "" {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "alert policy name is required")
	}

	dims := make(map[string]string, len(cfg.Dimensions))
	for k, v := range cfg.Dimensions {
		dims[k] = v
	}

	now := m.opts.Clock.Now()

	alarm := &alarmData{
		Name:                       cfg.Name,
		Namespace:                  cfg.Namespace,
		MetricName:                 cfg.MetricName,
		Dimensions:                 dims,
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

		EvaluateLowSampleCountPercentile: cfg.EvaluateLowSampleCountPercentile,
		EvaluationWindow:                 copyWindow(cfg.EvaluationWindow),

		Policy: policy,
	}

	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	m.unwatchLocked(cfg.Name)
	m.metrics.Watch(cfg.Name, m.alarmMetrics(alarm))

	fires := m.evaluateLocked(alarm, now)
	m.alarms.Set(cfg.Name, alarm)

	return fires, nil
}

// DeleteAlarm deletes the alert policy with the given name.
func (m *Mock) DeleteAlarm(_ context.Context, name string) error {
	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	m.unwatchLocked(name)

	if !m.alarms.Delete(name) {
		return cerrors.Newf(cerrors.NotFound, "alert policy %q not found", name)
	}

	return nil
}

// DescribeAlarms returns alert policies matching the given names, or all policies if names is empty.
func (m *Mock) DescribeAlarms(ctx context.Context, names []string) ([]driver.AlarmInfo, error) {
	m.evaluateDue(ctx, m.opts.Clock.Now())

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

// SetAlarmState manually sets the state of an alert policy. Like a metric-driven
// transition, a state change records a history entry.
func (m *Mock) SetAlarmState(ctx context.Context, name, state, reason string) error {
	if !alarmeval.ValidState(state) {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid alarm state %q: must be OK, ALARM or INSUFFICIENT_DATA", state)
	}

	now := m.opts.Clock.Now()

	m.alarmMu.Lock()

	var fire *incidentFire

	found, _ := m.alarms.Mutate(name, func(p **alarmData) error {
		// The forced state holds for one evaluation interval.
		(*p).LastEvaluatedAt = now
		fire = m.transitionLocked(*p, state, reason, now)
		(*p).StateReason = reason

		return nil
	})

	m.alarmMu.Unlock()

	if !found {
		return cerrors.Newf(cerrors.NotFound, "alert policy %q not found", name)
	}

	m.deliver(ctx, []*incidentFire{fire})

	return nil
}

// SetAlarmActions replaces an alert policy's notification targets (AlarmActions)
// in place, preserving the alarm's current State/StateReason/history and its
// evaluation config: a subsequent breach delivers to the new channel set.
// actions is copied defensively.
func (m *Mock) SetAlarmActions(_ context.Context, name string, actions []string) error {
	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	found, _ := m.alarms.Mutate(name, func(p **alarmData) error {
		(*p).AlarmActions = append([]string{}, actions...)

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "alert policy %q not found", name)
	}

	return nil
}

// CreateNotificationChannel creates a new notification channel and returns its info.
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

	id, _ := nextID()
	ch := &driver.NotificationChannelInfo{
		ID:       id,
		Name:     cfg.Name,
		Type:     cfg.Type,
		Endpoint: cfg.Endpoint,
		Tags:     tags,
	}

	m.channels.Set(ch.ID, ch)

	return ch, nil
}

// UpdateNotificationChannel applies apply to a copy of the stored channel and
// persists it, keeping the channel's stable ID (and thus its resource name).
// It backs the wire layer's notificationChannels.patch. Mutating a copy rather
// than the stored pointer avoids racing a concurrent Get/List that shares it.
func (m *Mock) UpdateNotificationChannel(
	_ context.Context, id string, apply func(*driver.NotificationChannelInfo),
) (*driver.NotificationChannelInfo, error) {
	existing, ok := m.channels.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "notification channel %q not found", id)
	}

	updated := *existing

	if existing.Tags != nil {
		tags := make(map[string]string, len(existing.Tags))
		for k, v := range existing.Tags {
			tags[k] = v
		}

		updated.Tags = tags
	}

	apply(&updated)
	m.channels.Set(id, &updated)

	return &updated, nil
}

// DeleteNotificationChannel deletes the notification channel with the given ID.
func (m *Mock) DeleteNotificationChannel(_ context.Context, id string) error {
	if !m.channels.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "notification channel %q not found", id)
	}

	return nil
}

// GetNotificationChannel returns the notification channel with the given ID.
func (m *Mock) GetNotificationChannel(_ context.Context, id string) (*driver.NotificationChannelInfo, error) {
	ch, ok := m.channels.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "notification channel %q not found", id)
	}

	return ch, nil
}

// ListNotificationChannels returns all notification channels.
func (m *Mock) ListNotificationChannels(_ context.Context) ([]driver.NotificationChannelInfo, error) {
	all := m.channels.All()
	result := make([]driver.NotificationChannelInfo, 0, len(all))

	for _, ch := range all {
		result = append(result, *ch)
	}

	return result, nil
}

// GetAlarmHistory returns an alert policy's history entries newest-first (matching
// CloudWatch's default TimestampDescending order); when limit > 0 it keeps the
// newest limit entries.
func (m *Mock) GetAlarmHistory(ctx context.Context, alarmName string, limit int) ([]driver.AlarmHistoryEntry, error) {
	m.evaluateDue(ctx, m.opts.Clock.Now())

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

func sumValues(values []float64) float64 {
	sum := 0.0

	for _, v := range values {
		sum += v
	}

	return sum
}

func minValue(values []float64) float64 {
	result := math.MaxFloat64

	for _, v := range values {
		if v < result {
			result = v
		}
	}

	return result
}

func maxValue(values []float64) float64 {
	result := -math.MaxFloat64

	for _, v := range values {
		if v > result {
			result = v
		}
	}

	return result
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
