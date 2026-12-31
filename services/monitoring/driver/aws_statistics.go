package driver

import (
	"context"
	"time"
)

// MetricStatisticsInput is a GetMetricStatistics request of AWS CloudWatch. It
// asks for either Statistics or ExtendedStatistics.
type MetricStatisticsInput struct {
	Namespace          string
	MetricName         string
	Dimensions         map[string]string
	StartTime          time.Time
	EndTime            time.Time
	Period             int
	Unit               string // every unit when empty
	Statistics         []string
	ExtendedStatistics []string
}

// MetricStatistics is one datapoint of GetMetricStatistics. A nil statistic was
// not asked for; one that is 0 was.
type MetricStatistics struct {
	Timestamp   time.Time
	SampleCount *float64
	Average     *float64
	Sum         *float64
	Minimum     *float64
	Maximum     *float64
	Unit        string
	// ExtendedStatistics maps each requested percentile to its value.
	ExtendedStatistics map[string]float64
}

// MetricStatisticsReader is an OPTIONAL capability, discovered by type
// assertion: AWS CloudWatch reads several statistics of a metric at once.
type MetricStatisticsReader interface {
	// GetMetricStatistics returns the datapoints oldest first, then by unit.
	GetMetricStatistics(ctx context.Context, in *MetricStatisticsInput) ([]MetricStatistics, error)
}
