package driver

import "context"

// The anomaly detector types an AnomalyDetectorFilter names.
const (
	DetectorTypeSingleMetric = "SINGLE_METRIC"
	DetectorTypeMetricMath   = "METRIC_MATH"
)

// AlarmMetricFilter names one metric. Every field but Namespace, MetricName and
// Dimensions only narrows the answer when set.
type AlarmMetricFilter struct {
	Namespace, MetricName        string
	Dimensions                   map[string]string
	Statistic, ExtendedStatistic string
	Period                       int
	Unit                         string
}

// AnomalyDetectorFilter selects anomaly detectors. No Types means the ones on a
// single metric, and the other fields only narrow those: a detector matches
// when it has at least these Dimensions.
type AnomalyDetectorFilter struct {
	Types                 []string
	Namespace, MetricName string
	Dimensions            map[string]string
	// MaxResults is the page size the caller asked for, nil for the default. It
	// is checked here; the caller cuts the pages.
	MaxResults *int
}

// MetricAlarmFinder is an OPTIONAL capability, discovered by type assertion:
// AWS CloudWatch finds the alarms on a metric.
type MetricAlarmFinder interface {
	// DescribeAlarmsForMetric returns the alarms on exactly this metric, by name.
	DescribeAlarmsForMetric(ctx context.Context, filter *AlarmMetricFilter) ([]AlarmInfo, error)
}

// AnomalyDetectorFinder is an OPTIONAL capability, discovered by type
// assertion: AWS CloudWatch lists its anomaly detectors.
type AnomalyDetectorFinder interface {
	DescribeAnomalyDetectors(ctx context.Context, filter *AnomalyDetectorFilter) ([]AnomalyDetector, error)
}
