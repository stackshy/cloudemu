// Package driver defines the interface for monitoring service implementations.
package driver

import (
	"context"
	"time"
)

// MetricIdentifier names one metric by namespace + name. It's used by the
// AWS-local detailed metric listing that backs a namespace-less ListMetrics
// ("list all") so each returned metric keeps its real namespace.
type MetricIdentifier struct {
	Namespace  string
	MetricName string
	Dimensions map[string]string
}

// StatisticSet is a pre-aggregated metric sample: the SampleCount/Sum/Minimum/
// Maximum a caller supplies via PutMetricData's StatisticValues instead of a
// single Value. It lets the series answer every statistic without the raw
// observations.
type StatisticSet struct {
	SampleCount float64
	Sum         float64
	Minimum     float64
	Maximum     float64
}

// MetricDatum is a single metric data point. A datum carries either a single
// Value, a pre-aggregated StatisticValues set, or paired Values/Counts arrays
// (each Values[i] observed Counts[i] times); the later two let a caller publish
// aggregated data without the individual observations. A datum read back from a
// metric store may carry a StatisticValues set together with its Values.
type MetricDatum struct {
	Namespace       string
	MetricName      string
	Value           float64
	Unit            string
	Dimensions      map[string]string
	Timestamp       time.Time
	StatisticValues *StatisticSet
	Values          []float64
	Counts          []float64
	// GCP carries the Cloud Monitoring series identity of a point written
	// through timeSeries.create. Nil for every other writer.
	GCP *GCPPointMeta `json:",omitempty"`
}

// GetMetricInput configures a metric retrieval operation.
type GetMetricInput struct {
	Namespace  string
	MetricName string
	Dimensions map[string]string
	StartTime  time.Time
	EndTime    time.Time
	Period     int    // seconds
	Stat       string // "Average", "Sum", "Minimum", "Maximum", "SampleCount", or an extended statistic such as "p99"
	Unit       string // only data stored with this unit; "" means any unit
}

// MetricDataResult is a set of metric data points.
type MetricDataResult struct {
	Timestamps []time.Time
	Values     []float64
	Unit       string // the unit stored with the underlying datapoints, if any
}

// MetricStat names one metric and how to aggregate it: the statistic over
// each Period, optionally only for data stored with Unit.
type MetricStat struct {
	Namespace  string
	MetricName string
	Dimensions map[string]string
	Period     int
	Stat       string
	Unit       string
}

// MetricDataQuery is one entry of a metric-math query list. It has either a
// MetricStat or an Expression that combines other entries by ID. A nil
// ReturnData means true.
type MetricDataQuery struct {
	ID         string
	Expression string
	Label      string
	ReturnData *bool
	// Period is the granularity of an Expression entry's points. Zero means
	// the entries it references use their own periods.
	Period     int
	AccountID  string
	MetricStat *MetricStat
}

// AlarmConfig describes an alarm to create.
type AlarmConfig struct {
	Name                    string
	Namespace               string
	MetricName              string
	Dimensions              map[string]string
	ComparisonOperator      string // "GreaterThanThreshold", "LessThanThreshold", etc.
	Threshold               float64
	ThresholdSet            bool // the caller gave Threshold, also when it is 0
	Period                  int
	EvaluationPeriods       int
	DatapointsToAlarm       int // M in the M-of-N rule; 0 defaults to EvaluationPeriods
	Stat                    string
	ExtendedStatistic       string   // percentile statistic (e.g. "p95"); alternative to Stat
	Unit                    string   // the metric unit the alarm watches
	TreatMissingData        string   // "missing" (default), "notBreaching", "breaching", "ignore"
	AlarmActions            []string // channel IDs to notify on ALARM
	OKActions               []string // channel IDs to notify on OK
	InsufficientDataActions []string // channel IDs to notify on INSUFFICIENT_DATA
	AlarmDescription        string
	ActionsEnabled          *bool // nil defaults to true (AWS semantics)
	Tags                    map[string]string
	// Metrics makes this a metric-math alarm. It replaces Namespace,
	// MetricName, Dimensions, Period, Stat and Unit. The one entry that
	// returns data is the series the alarm watches.
	Metrics []MetricDataQuery
	// ThresholdMetricID names the Metrics entry that supplies the threshold
	// band of an anomaly detection alarm.
	ThresholdMetricID string
	// EvaluateLowSampleCountPercentile is "evaluate" (the default when empty)
	// or "ignore" for a percentile alarm.
	EvaluateLowSampleCountPercentile string
	// EvaluationWindow selects a sliding or wall clock window. Nil means the
	// default sliding window.
	EvaluationWindow *EvaluationWindow
}

// EvaluationWindow is the PutMetricAlarm EvaluationWindow union.
type EvaluationWindow struct {
	// WallClock is true for a WallClockWindow and false for a SlidingWindow.
	WallClock bool
	// Timezone is the WallClockWindow time zone. Empty means UTC.
	Timezone string
}

// AlarmInfo describes an alarm.
type AlarmInfo struct {
	Name                    string
	Namespace               string
	MetricName              string
	State                   string // "OK", "ALARM", "INSUFFICIENT_DATA"
	ComparisonOperator      string
	Threshold               float64
	StateReason             string
	StateReasonData         string // JSON; set by AWS CloudWatch, empty for the others
	StateUpdatedTimestamp   time.Time
	Period                  int
	EvaluationPeriods       int
	DatapointsToAlarm       int
	Statistic               string
	ExtendedStatistic       string
	Unit                    string
	TreatMissingData        string
	ActionsEnabled          bool
	AlarmActions            []string
	OKActions               []string
	InsufficientDataActions []string
	AlarmDescription        string
	AlarmArn                string
	Dimensions              map[string]string
	// Tags are the alarm's resource tags. Populated by providers that store
	// them (AWS CloudWatch alarm tags); empty for the others.
	Tags map[string]string
	// StateTransitionedTimestamp is when State last changed.
	StateTransitionedTimestamp time.Time
	// AlarmConfigurationUpdatedTimestamp is when the configuration was last
	// put. Populated by AWS CloudWatch; zero for the others.
	AlarmConfigurationUpdatedTimestamp time.Time
	// Metrics and ThresholdMetricID echo a metric-math alarm's query list.
	Metrics           []MetricDataQuery
	ThresholdMetricID string
	// EvaluateLowSampleCountPercentile and EvaluationWindow echo the alarm's
	// configuration.
	EvaluateLowSampleCountPercentile string
	EvaluationWindow                 *EvaluationWindow
}

// TimeRange is a closed span of time, such as an anomaly detector's
// excluded training range.
type TimeRange struct {
	StartTime time.Time
	EndTime   time.Time
}

// AnomalyDetector is an anomaly detection model. The single-metric form
// names one metric and statistic. The metric-math form sets Metrics instead.
type AnomalyDetector struct {
	AccountID  string
	Namespace  string
	MetricName string
	Dimensions map[string]string
	Stat       string
	// Metrics makes this a metric-math detector. The entry that returns data
	// is the series the model is trained on.
	Metrics []MetricDataQuery
	// ExcludedTimeRanges are left out of training.
	ExcludedTimeRanges []TimeRange
	MetricTimezone     string
	PeriodicSpikes     *bool
	// StateValue is output only: PENDING_TRAINING, TRAINED_INSUFFICIENT_DATA
	// or TRAINED.
	StateValue string
}

// NotificationChannelConfig describes a notification channel.
type NotificationChannelConfig struct {
	Name     string
	Type     string // "email", "webhook", "queue", "function"
	Endpoint string
	Tags     map[string]string
}

// NotificationChannelInfo describes a notification channel.
type NotificationChannelInfo struct {
	ID       string
	Name     string
	Type     string
	Endpoint string
	Tags     map[string]string
}

// AlarmHistoryEntry describes a state change or action in alarm history.
type AlarmHistoryEntry struct {
	AlarmName string
	Timestamp time.Time
	OldState  string
	NewState  string
	// HistoryItemType classifies the entry (e.g. "StateUpdate",
	// "ConfigurationUpdate", "Action"); empty is treated as "StateUpdate".
	HistoryItemType string
	Reason          string
	// OldStateReasonData and NewStateReasonData are the JSON reason data on
	// each side of a state change. Empty when the provider does not set it.
	OldStateReasonData string
	NewStateReasonData string
}

// Monitoring is the interface that monitoring provider implementations must satisfy.
//
//cloudemu:primary
type Monitoring interface {
	PutMetricData(ctx context.Context, data []MetricDatum) error
	GetMetricData(ctx context.Context, input GetMetricInput) (*MetricDataResult, error)
	ListMetrics(ctx context.Context, namespace string) ([]string, error)

	CreateAlarm(ctx context.Context, config AlarmConfig) error
	DeleteAlarm(ctx context.Context, name string) error
	DescribeAlarms(ctx context.Context, names []string) ([]AlarmInfo, error)
	SetAlarmState(ctx context.Context, name, state, reason string) error

	// Notification Channels
	CreateNotificationChannel(ctx context.Context, config NotificationChannelConfig) (*NotificationChannelInfo, error)
	DeleteNotificationChannel(ctx context.Context, id string) error
	GetNotificationChannel(ctx context.Context, id string) (*NotificationChannelInfo, error)
	ListNotificationChannels(ctx context.Context) ([]NotificationChannelInfo, error)

	// Alarm History
	GetAlarmHistory(ctx context.Context, alarmName string, limit int) ([]AlarmHistoryEntry, error)
}
