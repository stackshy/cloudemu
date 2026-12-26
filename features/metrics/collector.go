package metrics

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

// The series Intercept records per cloud, service, native service and
// operation.
const (
	callsTotal   = "calls_total"
	errorsTotal  = "errors_total"
	callDuration = "call_duration"
)

// Collector collects in-memory metrics. It is a config.Interceptor: pass it to
// a provider with config.WithInterceptors. It keeps one series per name, type
// and label set, however many observations it gets.
type Collector struct {
	clock config.Clock

	mu      sync.RWMutex
	metrics map[seriesKey]*series
}

// series is a metric and its place in the order the series were first seen.
type series struct {
	Metric
	place int
}

// seriesKey identifies a series; labels is the sorted, quoted label set.
type seriesKey struct {
	name   string
	typ    MetricType
	labels string
}

// NewCollector returns a collector that takes time from clock: the call
// durations and the timestamps. Pass the provider's clock. clock is required;
// NewCollector panics without one.
func NewCollector(clock config.Clock) *Collector {
	if clock == nil {
		panic("metrics: NewCollector needs a clock, such as config.RealClock{}")
	}

	return &Collector{clock: clock, metrics: make(map[seriesKey]*series)}
}

// Intercept counts one driver call in calls_total, its duration in
// call_duration and its failure in errors_total, labeled cloud, service, native
// and operation. It sees the result the caller gets, injected errors included.
func (c *Collector) Intercept(ctx context.Context, call *config.Call, next func(context.Context) error) error {
	start := c.clock.Now()
	err := next(ctx)
	took := c.clock.Since(start)

	labels := map[string]string{
		"cloud": call.Cloud, "service": call.Service, "native": call.Native, "operation": call.Operation,
	}

	c.Counter(callsTotal, 1, labels)
	c.Histogram(callDuration, took, labels)

	if err != nil {
		c.Counter(errorsTotal, 1, labels)
	}

	return err
}

// Counter adds value to a counter.
func (c *Collector) Counter(name string, value float64, labels map[string]string) {
	c.observe(name, CounterType, labels, func(m *Metric) { m.Value += value })
}

// Gauge sets a gauge to value.
func (c *Collector) Gauge(name string, value float64, labels map[string]string) {
	c.observe(name, GaugeType, labels, func(m *Metric) { m.Value = value })
}

// Histogram adds a duration to a histogram.
func (c *Collector) Histogram(name string, duration time.Duration, labels map[string]string) {
	seconds := duration.Seconds()

	c.observe(name, HistogramType, labels, func(m *Metric) {
		m.Value += seconds

		if m.Buckets == nil {
			m.Buckets = durationBuckets()
		}

		i := sort.Search(len(m.Buckets), func(i int) bool { return seconds <= m.Buckets[i].UpperBound })
		if i < len(m.Buckets) {
			m.Buckets[i].Count++
		}
	})
}

// durationBuckets returns the empty buckets of a histogram: 1 ms to 10 s, the
// range of a call with latency or chaos.
func durationBuckets() []Bucket {
	return []Bucket{
		{UpperBound: 0.001},
		{UpperBound: 0.005},
		{UpperBound: 0.01},
		{UpperBound: 0.05},
		{UpperBound: 0.1},
		{UpperBound: 0.5},
		{UpperBound: 1},
		{UpperBound: 5},
		{UpperBound: 10},
	}
}

// observe applies update to a series, which it adds when it is new.
func (c *Collector) observe(name string, typ MetricType, labels map[string]string, update func(*Metric)) {
	key := seriesKey{name: name, typ: typ, labels: labelKey(labels)}
	now := c.clock.Now()

	c.mu.Lock()
	defer c.mu.Unlock()

	m, ok := c.metrics[key]
	if !ok {
		m = &series{Metric: Metric{Name: name, Type: typ, Labels: maps.Clone(labels)}, place: len(c.metrics)}
		c.metrics[key] = m
	}

	update(&m.Metric)

	m.Count++
	m.Timestamp = now
}

// labelKey renders a label set the same way whatever its map order.
func labelKey(labels map[string]string) string {
	var out []byte

	for _, k := range slices.Sorted(maps.Keys(labels)) {
		out = strconv.AppendQuote(out, k)
		out = strconv.AppendQuote(out, labels[k])
	}

	return string(out)
}

// All returns a copy of every series, in the order first seen.
func (c *Collector) All() []Metric {
	c.mu.RLock()
	defer c.mu.RUnlock()

	result := make([]Metric, len(c.metrics))

	for _, m := range c.metrics {
		out := m.Metric
		out.Labels = maps.Clone(m.Labels)
		out.Buckets = slices.Clone(m.Buckets)
		result[m.place] = out
	}

	return result
}

// Reset clears all collected metrics.
func (c *Collector) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.metrics = make(map[seriesKey]*series)
}
