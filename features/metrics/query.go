package metrics

// Query provides filtering over collected metrics.
type Query struct {
	metrics []Metric
}

// NewQuery creates a Query from a collector.
func NewQuery(c *Collector) *Query {
	return &Query{metrics: c.All()}
}

// ByName filters metrics by name.
func (q *Query) ByName(name string) *Query {
	var filtered []Metric

	for _, m := range q.metrics {
		if m.Name == name {
			filtered = append(filtered, m)
		}
	}

	return &Query{metrics: filtered}
}

// ByType filters metrics by type.
func (q *Query) ByType(t MetricType) *Query {
	var filtered []Metric

	for _, m := range q.metrics {
		if m.Type == t {
			filtered = append(filtered, m)
		}
	}

	return &Query{metrics: filtered}
}

// ByLabel filters metrics that have the given label key=value.
func (q *Query) ByLabel(key, value string) *Query {
	var filtered []Metric

	for _, m := range q.metrics {
		if m.Labels[key] == value {
			filtered = append(filtered, m)
		}
	}

	return &Query{metrics: filtered}
}

// Count returns the number of observations in the matching series, such as the
// number of calls in calls_total. Results holds the series themselves.
func (q *Query) Count() int {
	total := 0

	for _, m := range q.metrics {
		total += m.Count
	}

	return total
}

// Sum returns the sum of all matching metric values.
func (q *Query) Sum() float64 {
	var total float64

	for _, m := range q.metrics {
		total += m.Value
	}

	return total
}

// Average returns the sum of the matching values divided by the number of
// observations, or 0 if there are none. It is meant for histograms, such as
// call_duration, which is in seconds. A counter or gauge keeps only one value
// per series, so the result there is not a mean of the observations.
func (q *Query) Average() float64 {
	count := q.Count()
	if count == 0 {
		return 0
	}

	return q.Sum() / float64(count)
}

// Results returns the matching series.
func (q *Query) Results() []Metric {
	result := make([]Metric, len(q.metrics))
	copy(result, q.metrics)

	return result
}
