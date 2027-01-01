package monitoring

import (
	"context"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	labelProject  = "project_id"
	labelInstance = "instance_id"
	labelZone     = "zone"

	resourceGCE    = "gce_instance"
	resourceGlobal = "global"
)

// seriesID is the identity of the time series a datum belongs to.
type seriesID struct {
	project        string
	metricType     string
	metricLabels   map[string]string
	resourceType   string
	resourceLabels map[string]string
	metricKind     string
	valueType      string
}

func (s *seriesID) key() string {
	ts := driver.GCPTimeSeries{
		MetricType: s.metricType, MetricLabels: s.metricLabels,
		ResourceType: s.resourceType, ResourceLabels: s.resourceLabels,
	}

	return s.project + "|" + ts.Key()
}

// seriesOf returns the identity of a stored series. A series another service
// sent only has dimensions, from which the monitored resource is derived.
func (m *Mock) seriesOf(stored *metricstore.Series) seriesID {
	mtype := stored.Key.Namespace + "/" + stored.Key.Name
	if written(stored.Dimensions) {
		return writtenSeries(mtype, stored.Dimensions)
	}

	project := stored.Dimensions[labelProject]
	if project == "" {
		project = m.opts.ProjectID
	}

	s := seriesID{
		project: project, metricType: mtype, metricLabels: map[string]string{},
		resourceType: resourceGlobal, resourceLabels: map[string]string{labelProject: project},
		metricKind: kindGauge, valueType: typeDouble,
	}

	m.splitDimensions(&s, stored.Dimensions)

	return s
}

// GCPListTimeSeries returns the series matching the query, newest point first.
func (m *Mock) GCPListTimeSeries(_ context.Context, q *driver.GCPTimeSeriesQuery) ([]driver.GCPTimeSeries, error) {
	filter, err := checkSeriesQuery(q)
	if err != nil {
		return nil, err
	}

	start := q.StartTime
	if start.IsZero() {
		start = q.EndTime
	}

	groups, types := m.collectSeries(q, filter, start)
	if types > 1 {
		return nil, invalidField(fieldFilter, "the filter must select a single metric type.")
	}

	return aggregate(sortedSeries(groups), q, start)
}

// sortedSeries lists the series in the order of their ids, newest point first.
func sortedSeries(groups map[string]*driver.GCPTimeSeries) []driver.GCPTimeSeries {
	out := make([]driver.GCPTimeSeries, 0, len(groups))

	for _, id := range slices.Sorted(maps.Keys(groups)) {
		s := groups[id]
		slices.SortStableFunc(s.Points, func(a, b driver.GCPPoint) int { return b.EndTime.Compare(a.EndTime) })
		out = append(out, *s)
	}

	return out
}

// firstPoint is the earliest timestamp a query reads. Alignment windows reach
// one period before the interval, and a delta needs the point before that.
func firstPoint(agg *driver.GCPAggregation, start time.Time) time.Time {
	switch {
	case agg == nil:
		return start
	case agg.PerSeriesAligner == alignPrefix+fnDelta || agg.PerSeriesAligner == alignPrefix+fnRate:
		return time.Time{}
	default:
		return start.Add(-agg.AlignmentPeriod)
	}
}

// anyResolution reads the data of a series at whatever resolution it is kept.
const anyResolution = math.MaxInt64

// collectSeries groups the matching points by series and counts the metric
// types the filter selected. Points are read from start on, and before it as
// far as the aggregation of the query needs them.
func (m *Mock) collectSeries(
	q *driver.GCPTimeSeriesQuery, filter *filterExpr, start time.Time,
) (groups map[string]*driver.GCPTimeSeries, types int) {
	groups = map[string]*driver.GCPTimeSeries{}
	matched := map[string]bool{}
	from := firstPoint(q.Aggregation, start)

	series := m.matchStored(q.Project, filter)
	for i := range series {
		stored := &series[i]
		matched[stored.id.metricType] = true

		// Points of other services start a minute, so the first one counts too.
		first := from
		if !stored.written {
			first = m.metrics.Align(stored.Key.Namespace, from)
		}

		data := m.metrics.Query(stored.Key, m.metrics.Align(stored.Key.Namespace, from), q.EndTime.Add(1), anyResolution)
		for j := range data {
			if !data[j].Timestamp.Before(first) && !data[j].Timestamp.After(q.EndTime) {
				addPoint(groups, &stored.id, &data[j])
			}
		}
	}

	return groups, len(matched)
}

// storedSeries is a series of the store with its Cloud Monitoring identity.
type storedSeries struct {
	metricstore.Series
	id      seriesID
	written bool
}

// matchStored lists the stored series of a project that match a filter.
func (m *Mock) matchStored(project string, filter *filterExpr) []storedSeries {
	var (
		only metricstore.Metric
		out  []storedSeries
	)

	if types := exactTypes(filter); len(types) == 1 {
		only.Namespace, only.Name = splitMetricType(types[0])
	}

	series := m.metrics.Match(only.Namespace, only.Name, nil)
	for i := range series {
		id := m.seriesOf(&series[i])
		if id.project == project && matchSeries(&id, filter) {
			out = append(out, storedSeries{Series: series[i], id: id, written: written(series[i].Dimensions)})
		}
	}

	return out
}

// exactTypes are the metric types a filter names in full, or nil when it
// selects them another way.
func exactTypes(filter *filterExpr) []string {
	if filter == nil {
		return nil
	}

	if c := filter.clause; c != nil {
		if c.key == keyMetricType && c.op == opEq && (c.fn == "" || c.fn == fnOneOf) {
			return c.values
		}

		return nil
	}

	if filter.anyOf {
		return nil
	}

	for i := range filter.terms {
		if types := exactTypes(&filter.terms[i]); types != nil {
			return types
		}
	}

	return nil
}

func checkSeriesQuery(q *driver.GCPTimeSeriesQuery) (*filterExpr, error) {
	if q.Filter == "" {
		return nil, invalidField(fieldFilter, "a filter naming a metric type is required.")
	}

	filter, err := parseFilter(q.Filter)
	if err != nil {
		return nil, err
	}

	if err := checkSeriesFilter(filter); err != nil {
		return nil, err
	}

	return filter, checkQueryInterval(q)
}

func checkSeriesFilter(filter *filterExpr) error {
	for _, c := range filter.clauses() {
		if c.key != keyMetricType && c.key != keyResourceType && !strings.HasPrefix(c.key, keyMetricLabels) &&
			!strings.HasPrefix(c.key, keyResourceLabels) {
			return unsupportedFilterField(c.key)
		}
	}

	if !filter.restricts(keyMetricType) {
		return invalidField(fieldFilter, "the filter must specify a metric type.")
	}

	return nil
}

func checkQueryInterval(q *driver.GCPTimeSeriesQuery) error {
	switch {
	case q.EndTime.IsZero():
		return invalidField("interval.end_time", "an end time is required.")
	case !q.StartTime.IsZero() && q.StartTime.After(q.EndTime):
		return invalidField("interval", "the start time must not be after the end time.")
	case q.Secondary != nil && q.Aggregation == nil:
		return invalidField("secondary_aggregation", "it needs a primary aggregation.")
	default:
		return nil
	}
}

func matchSeries(s *seriesID, filter *filterExpr) bool {
	return filter.matches(func(c *clause) bool {
		var v string

		if k, ok := strings.CutPrefix(c.key, keyMetricLabels); ok {
			v = s.metricLabels[k]
		} else if k, ok := strings.CutPrefix(c.key, keyResourceLabels); ok {
			v = s.resourceLabels[k]
		} else if c.key == keyResourceType {
			v = s.resourceType
		} else {
			v = s.metricType
		}

		return c.matches(v)
	})
}

func addPoint(groups map[string]*driver.GCPTimeSeries, s *seriesID, d *driver.MetricDatum) {
	id := s.key()

	ts, ok := groups[id]
	if !ok {
		ts = &driver.GCPTimeSeries{
			MetricType: s.metricType, MetricLabels: s.metricLabels,
			ResourceType: s.resourceType, ResourceLabels: s.resourceLabels,
			MetricKind: s.metricKind, ValueType: s.valueType, Unit: d.Unit,
		}
		groups[id] = ts
	}

	value := sampleOf(s.metricType, d)
	p := driver.GCPPoint{StartTime: d.Timestamp, EndTime: d.Timestamp, Value: driver.GCPValue{Double: &value}}

	if g := d.GCP; g != nil {
		p.StartTime = g.StartTime
		if s.valueType != typeDouble {
			p.Value = driver.GCPValue{Bool: g.BoolValue, Int64: g.Int64Value, String: g.StringValue, Distribution: g.Distribution}
		}
	}

	ts.Points = append(ts.Points, p)
}

// sampleOf is the value of a datum as one point. The samples another service
// sent in a minute add up for a count and are averaged for any other metric.
func sampleOf(mtype string, d *driver.MetricDatum) float64 {
	stat := statAverage
	if strings.HasSuffix(mtype, "_count") {
		stat = "Sum"
	}

	v, _ := alarmeval.StatValue([]driver.MetricDatum{*d}, stat)

	return v
}
