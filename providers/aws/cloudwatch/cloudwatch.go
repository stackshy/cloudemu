// Package cloudwatch provides an in-memory mock implementation of AWS CloudWatch.
package cloudwatch

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricmath"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Compile-time check that Mock implements driver.Monitoring.
var _ driver.Monitoring = (*Mock)(nil)

// snsTopicARNPrefix identifies an alarm action that targets an SNS topic. Only
// these actions are delivered to a notification publisher; other action ARNs
// (Auto Scaling, EC2, etc.) are recorded but not fired.
const snsTopicARNPrefix = "arn:aws:sns:"

// Alarm states, matching the CloudWatch StateValue enum.
const (
	stateAlarm            = "ALARM"
	stateOK               = "OK"
	stateInsufficientData = "INSUFFICIENT_DATA"
)

// reasonDataTimeFormat is the timestamp layout CloudWatch uses in stateReasonData.
const reasonDataTimeFormat = "2006-01-02T15:04:05.000-0700"

// historyStateUpdate is the HistoryItemType stamped on a recorded state change.
const historyStateUpdate = "StateUpdate"

// ActionPublisher publishes an alarm-state-change notification to an SNS topic
// by ARN. It is satisfied by the SNS backend's PublishExternal, mirroring the
// S3 -> SNS notification wiring, so an alarm transition fans a message out to
// the topic's subscribers.
type ActionPublisher interface {
	PublishExternal(ctx context.Context, topicARN, message string) error
}

// Mock is an in-memory mock implementation of the AWS CloudWatch service.
type Mock struct {
	// alarmMu guards every alarm field and is taken before mu. SNS actions and
	// EventBridge events are published only after both are released.
	alarmMu         sync.Mutex
	mu              sync.RWMutex
	metrics         *metricstore.Store
	alarms          *memstore.Store[*alarmData]
	compositeAlarms *memstore.Store[*compositeAlarmData]
	dashboards      *memstore.Store[*storedDashboard]
	metricStreams   *memstore.Store[*storedMetricStream]
	channels        *memstore.Store[*driver.NotificationChannelInfo]
	// anomalyDetectors is keyed by detectorKey. Guarded by alarmMu.
	anomalyDetectors *memstore.Store[*anomalyDetectorData]
	history          []driver.AlarmHistoryEntry
	opts             *config.Options
	sns              ActionPublisher
	events           awsevents.Emitter
	// sources hold the metrics of other services that are computed on read.
	sources map[string]MetricSource
}

// SetSNSPublisher wires the SNS backend so an alarm state transition delivers
// its configured actions (AlarmActions / OKActions / InsufficientDataActions)
// to the SNS topics they name. Nil (the default) leaves actions un-fired.
func (m *Mock) SetSNSPublisher(p ActionPublisher) {
	m.sns = p
}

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
	StateReasonData         string
	StateUpdatedTimestamp   time.Time
	AlarmActions            []string
	OKActions               []string
	InsufficientDataActions []string
	AlarmDescription        string
	ActionsEnabled          bool
	AlarmArn                string
	Tags                    map[string]string
	// StateTransitionedTimestamp is when State last changed.
	StateTransitionedTimestamp time.Time
	// LastEvaluatedAt is when the alarm was last evaluated or had its state
	// set. The next lazy evaluation is due one EvaluationInterval later.
	LastEvaluatedAt time.Time
	// MetricQueryID is the id of the alarm's metric query in its state change
	// events. A new configuration gets a new id, as on AWS.
	MetricQueryID string
	// ConfigUpdatedAt is when the configuration was last put.
	ConfigUpdatedAt time.Time
	// Metrics and ThresholdMetricID are set on a metric-math alarm.
	Metrics           []driver.MetricDataQuery
	ThresholdMetricID string
	// EvaluateLowSampleCountPercentile is "", "evaluate" or "ignore".
	EvaluateLowSampleCountPercentile string
	// EvaluationWindow is nil for the default sliding window.
	EvaluationWindow *driver.EvaluationWindow
}

// New creates a new CloudWatch mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		metrics:          metricstore.New(opts.Clock, metricstore.CloudWatchPolicy()),
		alarms:           memstore.New[*alarmData](),
		compositeAlarms:  memstore.New[*compositeAlarmData](),
		dashboards:       memstore.New[*storedDashboard](),
		metricStreams:    memstore.New[*storedMetricStream](),
		channels:         memstore.New[*driver.NotificationChannelInfo](),
		anomalyDetectors: memstore.New[*anomalyDetectorData](),
		opts:             opts,
	}
}

// PutMetricData stores the datapoints of one API call and evaluates the alarms
// on their metrics. A call over the PutMetricData quota stores nothing.
// A datum without a timestamp gets the time it was received, as in AWS; the
// zero time would put it outside every query and alarm window.
func (m *Mock) PutMetricData(ctx context.Context, data []driver.MetricDatum) error {
	if len(data) == 0 {
		return errors.Newf(errors.InvalidArgument, "metric data is required")
	}

	for i := range data {
		if u := data[i].Unit; u != "" && !alarmeval.ValidUnit(u) {
			return refuse(reasonParameterValue, "The parameter MetricData.member."+strconv.Itoa(i+1)+
				".Unit must be a value in the set ["+strings.Join(alarmeval.Units(), ", ")+"]")
		}
	}

	if err := metricstore.CheckCloudWatchPut(data); err != nil {
		return err
	}

	m.storeMetrics(ctx, data, metricstore.OriginAPI)

	return nil
}

// AutoMetrics is the CloudWatch that the other emulated services send their own
// metrics to. Such a write is not a PutMetricData call: it has no quota, and
// it cannot add series past the emulator's cap.
type AutoMetrics struct{ *Mock }

// AutoMetrics returns the view of m for the other services.
func (m *Mock) AutoMetrics() AutoMetrics { return AutoMetrics{Mock: m} }

// PutMetricData stores metrics an emulated service sends about itself.
func (a AutoMetrics) PutMetricData(ctx context.Context, data []driver.MetricDatum) error {
	a.storeMetrics(ctx, data, metricstore.OriginInternal)

	return nil
}

// storeMetrics stores datapoints and evaluates the alarms on their metrics. A
// datum without a timestamp is stamped with the time it is received.
func (m *Mock) storeMetrics(ctx context.Context, data []driver.MetricDatum, origin metricstore.Origin) {
	received := m.opts.Clock.Now()
	updated := make(map[metricstore.Metric]bool)

	for i := range data {
		d := data[i]
		if d.Timestamp.IsZero() {
			d.Timestamp = received.UTC()
		}

		m.metrics.Put(&d, origin)

		updated[metricstore.Metric{Namespace: d.Namespace, Name: d.MetricName}] = true
	}

	m.evaluateMetricAlarms(ctx, updated)
}

// GetMetricData retrieves metric data for the given query, filtering by time range and
// computing the requested statistic. The start is rounded down to the
// resolution data of that age is kept at, as GetMetricStatistics documents.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) GetMetricData(ctx context.Context, input driver.GetMetricInput) (*driver.MetricDataResult, error) {
	// Zero keeps meaning the one-minute default. Any other value follows the
	// AWS Period rule, so it cannot overflow the bucket step.
	if input.Period != 0 {
		if err := m.ValidatePeriod("Period", input.Period); err != nil {
			return nil, err
		}
	}

	input.StartTime = m.metrics.Align(input.Namespace, input.StartTime)

	src := m.readSources(ctx, input.Namespace)

	return m.readMetric(&input, &src), nil
}

// readMetric aggregates one metric over the input's periods.
func (m *Mock) readMetric(input *driver.GetMetricInput, src *sourced) *driver.MetricDataResult {
	data := m.metricDatums(src, input.Namespace, input.MetricName, input.Dimensions, input.Unit, input.StartTime, input.EndTime, input.Period)

	return buildMetricResult(data, input.StartTime, periodOrDefault(input.Period), input.Stat)
}

// metricDatums reads the stored and sourced data of one series in [from, to)
// that a period of so many seconds can use, oldest first, limited to a unit
// unless it is empty.
func (m *Mock) metricDatums(
	src *sourced, namespace, name string, dims map[string]string, unit string, from, to time.Time, period int,
) []driver.MetricDatum {
	step := time.Duration(periodOrDefault(period)) * time.Second
	data := m.metrics.Query(metricstore.KeyOf(namespace, name, dims), from, to, step)

	if own := src.datums(namespace, name, dims, from, to, step); len(own) > 0 {
		data = append(data, own...)
		slices.SortStableFunc(data, func(a, b driver.MetricDatum) int { return a.Timestamp.Compare(b.Timestamp) })
	}

	return slices.DeleteFunc(data, func(d driver.MetricDatum) bool { return !alarmeval.MatchUnit(d.Unit, unit) })
}

func periodOrDefault(period int) int {
	if period <= 0 {
		return defaultPeriodSeconds
	}

	return period
}

// MetricUnits returns the sorted distinct units of the data a query would
// read, with a unit-less datum counted as None. Unit in the query is ignored.
// GetMetricStatistics uses it to return one datapoint per unit, as AWS does
// when the caller omits Unit.
func (m *Mock) MetricUnits(ctx context.Context, in *driver.GetMetricInput) []string {
	units := []string{}
	src := m.readSources(ctx, in.Namespace)
	start := m.metrics.Align(in.Namespace, in.StartTime)

	data := m.metricDatums(&src, in.Namespace, in.MetricName, in.Dimensions, "", start, in.EndTime, in.Period)
	for i := range data {
		if u := alarmeval.EffectiveUnit(data[i].Unit); !slices.Contains(units, u) {
			units = append(units, u)
		}
	}

	slices.Sort(units)

	return units
}

// buildMetricResult aggregates datums sorted by time into one value per
// non-empty period from startTime. It makes one pass over the datums, so a
// long range with sparse data stays cheap.
func buildMetricResult(filtered []driver.MetricDatum, startTime time.Time, period int, stat string) *driver.MetricDataResult {
	result := &driver.MetricDataResult{Timestamps: []time.Time{}, Values: []float64{}}

	if len(filtered) == 0 {
		return result
	}

	// Carry the stored unit so the wire layer can echo it. Data put without a
	// unit reads back as None, like on AWS.
	result.Unit = alarmeval.EffectiveUnit(unitOf(filtered))

	// Count in whole seconds, so a long period cannot overflow a Duration.
	step := int64(period)
	if step <= 0 {
		return result
	}

	bucket := func(ts time.Time) int64 { return int64(ts.Sub(startTime)/time.Second) / step }

	for from := 0; from < len(filtered); {
		idx := bucket(filtered[from].Timestamp)

		to := from + 1
		for to < len(filtered) && bucket(filtered[to].Timestamp) == idx {
			to++
		}

		// A period where an extended statistic is not available, such as a
		// percentile over negative values, is left out as on AWS.
		if v, ok := alarmeval.StatValue(filtered[from:to], stat); ok {
			result.Timestamps = append(result.Timestamps, startTime.Add(time.Duration(idx*step)*time.Second))
			result.Values = append(result.Values, v)
		}

		from = to
	}

	return result
}

// unitOf returns the first non-empty unit among the data points, or "" if none
// carry a unit.
func unitOf(data []driver.MetricDatum) string {
	for i := range data {
		if data[i].Unit != "" {
			return data[i].Unit
		}
	}

	return ""
}

// ListMetrics returns unique metric names for the given namespace.
func (m *Mock) ListMetrics(ctx context.Context, namespace string) ([]string, error) {
	names := []string{}
	src := m.readSources(ctx, namespace)

	// The series come sorted, so equal names are next to each other.
	for _, s := range m.metrics.Match(namespace, "", nil) {
		if s.Key.Namespace == namespace {
			names = append(names, s.Key.Name)
		}
	}

	if own := src.metrics[namespace]; len(own) > 0 {
		for i := range own {
			names = append(names, own[i].MetricName)
		}

		slices.Sort(names)
	}

	return slices.Compact(names), nil
}

// ListMetricsDetailed returns every stored and sourced series as a (namespace, name,
// dimensions) entry. ListMetrics filters by an exact namespace, so a
// namespace-less "list all" call needs this to return real metrics tagged with
// their true namespace.
func (m *Mock) ListMetricsDetailed(ctx context.Context) ([]driver.MetricIdentifier, error) {
	return m.listSeries(ctx, time.Time{}), nil
}

// ListMetricsActive is ListMetricsDetailed limited to the series that had
// data put within the last `within`. ListMetrics uses it for its two-week
// visibility and for RecentlyActive.
func (m *Mock) ListMetricsActive(ctx context.Context, within time.Duration) ([]driver.MetricIdentifier, error) {
	return m.listSeries(ctx, m.opts.Clock.Now().Add(-within)), nil
}

// listSeries lists the series that had data put at or after cutoff, and the
// sourced ones, which always have current data.
func (m *Mock) listSeries(ctx context.Context, cutoff time.Time) []driver.MetricIdentifier {
	src := m.readSources(ctx, slices.Collect(maps.Keys(m.sources))...)
	all := m.metrics.Match("", "", nil)
	out := make([]driver.MetricIdentifier, 0, len(all))

	for i := range all {
		if !all[i].Received.Before(cutoff) {
			out = append(out, driver.MetricIdentifier{
				Namespace: all[i].Key.Namespace, MetricName: all[i].Key.Name, Dimensions: all[i].Dimensions,
			})
		}
	}

	return append(out, src.identifiers(out)...)
}

func copyDims(dims map[string]string) map[string]string {
	if len(dims) == 0 {
		return nil
	}

	out := make(map[string]string, len(dims))
	for k, v := range dims {
		out[k] = v
	}

	return out
}

// CreateNotificationChannel creates a new notification channel and returns its info.
func (m *Mock) CreateNotificationChannel(
	_ context.Context, cfg driver.NotificationChannelConfig,
) (*driver.NotificationChannelInfo, error) {
	if cfg.Name == "" {
		return nil, errors.Newf(errors.InvalidArgument, "channel name is required")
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

// DeleteNotificationChannel deletes the notification channel with the given ID.
func (m *Mock) DeleteNotificationChannel(_ context.Context, id string) error {
	if !m.channels.Delete(id) {
		return errors.Newf(errors.NotFound, "notification channel %q not found", id)
	}

	return nil
}

// GetNotificationChannel returns the notification channel with the given ID.
func (m *Mock) GetNotificationChannel(_ context.Context, id string) (*driver.NotificationChannelInfo, error) {
	ch, ok := m.channels.Get(id)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "notification channel %q not found", id)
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

// GetAlarmHistory returns an alarm's history entries newest-first (CloudWatch's
// default TimestampDescending order). When limit > 0 it keeps the newest limit
// entries. Passing limit <= 0 returns the full history so a caller can apply its
// own filters before truncating. Alarms that are due are evaluated first.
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

// SetAlarmActionsEnabled toggles ActionsEnabled for the named alarms. It backs
// the AWS-local EnableAlarmActions / DisableAlarmActions wire operations.
func (m *Mock) SetAlarmActionsEnabled(_ context.Context, names []string, enabled bool) error {
	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	for _, name := range names {
		found, _ := m.alarms.Mutate(name, func(a **alarmData) error {
			(*a).ActionsEnabled = enabled

			return nil
		})
		if !found {
			return errors.Newf(errors.NotFound, "alarm %q not found", name)
		}
	}

	return nil
}

// alarmTagsOf resolves an alarm name to its tag map. Metric and composite
// alarms share the same ARN shape (arn:...:alarm:NAME), so a TagResource /
// ListTagsForResource call carries no hint of which store holds the alarm; this
// looks in both, matching real CloudWatch where one tagging API serves both
// alarm types. The map is shared and read-only.
func (m *Mock) alarmTagsOf(name string) (map[string]string, bool) {
	if a, ok := m.alarms.Get(name); ok {
		return a.Tags, true
	}

	if c, ok := m.compositeAlarms.Get(name); ok {
		return c.Tags, true
	}

	return nil, false
}

// editAlarmTags runs fn on a private copy of the named alarm's tags (metric or
// composite) and stores it. It reports false when no alarm has the name.
func (m *Mock) editAlarmTags(name string, fn func(tags map[string]string)) bool {
	edit := func(tags *map[string]string) {
		if *tags == nil {
			*tags = map[string]string{}
		}

		fn(*tags)
	}

	if found, _ := m.alarms.Mutate(name, func(a **alarmData) error {
		edit(&(*a).Tags)

		return nil
	}); found {
		return true
	}

	found, _ := m.compositeAlarms.Mutate(name, func(c **compositeAlarmData) error {
		edit(&(*c).Tags)

		return nil
	})

	return found
}

// AddAlarmTags merges tags onto the named alarm (metric or composite), backing
// TagResource.
func (m *Mock) AddAlarmTags(_ context.Context, alarmName string, tags map[string]string) error {
	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	if !m.editAlarmTags(alarmName, func(target map[string]string) { maps.Copy(target, tags) }) {
		return errors.Newf(errors.NotFound, "alarm %q not found", alarmName)
	}

	return nil
}

// RemoveAlarmTags deletes the given tag keys from the named alarm (metric or
// composite), backing UntagResource.
func (m *Mock) RemoveAlarmTags(_ context.Context, alarmName string, keys []string) error {
	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	if !m.editAlarmTags(alarmName, func(target map[string]string) {
		for _, k := range keys {
			delete(target, k)
		}
	}) {
		return errors.Newf(errors.NotFound, "alarm %q not found", alarmName)
	}

	return nil
}

// AlarmTags returns a copy of the named alarm's tags (metric or composite),
// backing ListTagsForResource.
func (m *Mock) AlarmTags(_ context.Context, alarmName string) (map[string]string, error) {
	m.alarmMu.Lock()
	defer m.alarmMu.Unlock()

	target, ok := m.alarmTagsOf(alarmName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "alarm %q not found", alarmName)
	}

	return copyDims(target), nil
}

func toAlarmInfo(a *alarmData) driver.AlarmInfo {
	dims := make(map[string]string, len(a.Dimensions))
	for k, v := range a.Dimensions {
		dims[k] = v
	}

	tags := make(map[string]string, len(a.Tags))
	for k, v := range a.Tags {
		tags[k] = v
	}

	return driver.AlarmInfo{
		Name:                       a.Name,
		Namespace:                  a.Namespace,
		MetricName:                 a.MetricName,
		State:                      a.State,
		ComparisonOperator:         a.ComparisonOperator,
		Threshold:                  a.Threshold,
		StateReason:                a.StateReason,
		StateReasonData:            a.StateReasonData,
		StateUpdatedTimestamp:      a.StateUpdatedTimestamp,
		StateTransitionedTimestamp: a.StateTransitionedTimestamp,
		Period:                     a.Period,
		EvaluationPeriods:          a.EvaluationPeriods,
		DatapointsToAlarm:          a.DatapointsToAlarm,
		Statistic:                  a.Stat,
		ExtendedStatistic:          a.ExtendedStatistic,
		Unit:                       a.Unit,
		TreatMissingData:           a.TreatMissingData,
		ActionsEnabled:             a.ActionsEnabled,
		AlarmActions:               append([]string{}, a.AlarmActions...),
		OKActions:                  append([]string{}, a.OKActions...),
		InsufficientDataActions:    append([]string{}, a.InsufficientDataActions...),
		AlarmDescription:           a.AlarmDescription,
		AlarmArn:                   a.AlarmArn,
		Dimensions:                 dims,
		Tags:                       tags,
		Metrics:                    metricmath.Clone(a.Metrics),
		ThresholdMetricID:          a.ThresholdMetricID,

		AlarmConfigurationUpdatedTimestamp: a.ConfigUpdatedAt,
		EvaluateLowSampleCountPercentile:   a.EvaluateLowSampleCountPercentile,
		EvaluationWindow:                   cloneWindow(a.EvaluationWindow),
	}
}

// cloneWindow copies an evaluation window so callers cannot change the
// stored one.
func cloneWindow(w *driver.EvaluationWindow) *driver.EvaluationWindow {
	if w == nil {
		return nil
	}

	c := *w

	return &c
}
