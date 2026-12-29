// Package metrics counts and times the driver calls of a provider in memory.
//
//	col := metrics.NewCollector(config.RealClock{})
//	cloud := cloudemu.NewAWS(config.WithInterceptors(col))
package metrics

import "time"

// MetricType identifies the type of metric.
type MetricType int

const (
	CounterType MetricType = iota
	GaugeType
	HistogramType
)

// Metric is one series: every observation of one name, type and label set.
type Metric struct {
	Name string
	Type MetricType
	// Value is the total of a counter, the last value of a gauge, and the sum
	// of a histogram in seconds.
	Value  float64
	Labels map[string]string
	// Count is the number of observations.
	Count int
	// Buckets is set on a histogram. Observations longer than the last upper
	// bound are in Count only.
	Buckets []Bucket
	// Timestamp is the time of the last observation.
	Timestamp time.Time
}

// Bucket counts the observations of a histogram that took at most UpperBound
// seconds and more than the bucket before it.
type Bucket struct {
	UpperBound float64
	Count      int
}
