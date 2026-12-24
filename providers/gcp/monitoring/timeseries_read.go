package monitoring

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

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
	var b strings.Builder

	b.WriteString(s.project + "|" + s.metricType + "|" + s.resourceType)

	for _, labels := range []map[string]string{s.metricLabels, s.resourceLabels} {
		b.WriteByte('|')

		for _, k := range slices.Sorted(maps.Keys(labels)) {
			b.WriteString(k + "=" + strconv.Quote(labels[k]) + ";")
		}
	}

	return b.String()
}

// seriesOf derives a datum's series. Written points carry their identity. Points
// emitted by other services only have dimensions, from which the monitored
// resource is derived.
func (m *Mock) seriesOf(mtype string, d *driver.MetricDatum) seriesID {
	project := d.Dimensions[labelProject]
	if project == "" {
		project = m.opts.ProjectID
	}

	if g := d.GCP; g != nil {
		return seriesID{
			project: project, metricType: mtype, metricLabels: g.MetricLabels,
			resourceType: g.ResourceType, resourceLabels: g.ResourceLabels,
			metricKind: g.MetricKind, valueType: g.ValueType,
		}
	}

	s := seriesID{
		project: project, metricType: mtype, metricLabels: map[string]string{},
		resourceType: resourceGlobal, resourceLabels: map[string]string{labelProject: project},
		metricKind: kindGauge, valueType: typeDouble,
	}

	m.splitDimensions(&s, d.Dimensions)

	return s
}

// GCPListTimeSeries returns the series matching the query, newest point first.
func (m *Mock) GCPListTimeSeries(_ context.Context, q *driver.GCPTimeSeriesQuery) ([]driver.GCPTimeSeries, error) {
	clauses, err := checkSeriesQuery(q)
	if err != nil {
		return nil, err
	}

	start := q.StartTime
	if start.IsZero() {
		start = q.EndTime
	}

	// Alignment windows reach one period before the interval.
	from := firstPoint(q.Aggregation, start)

	groups, types := m.collectSeries(q, clauses, from)
	if types > 1 {
		return nil, invalidField(fieldFilter, "the filter must select a single metric type.")
	}

	out := make([]driver.GCPTimeSeries, 0, len(groups))

	for _, id := range slices.Sorted(maps.Keys(groups)) {
		s := groups[id]
		slices.SortStableFunc(s.Points, func(a, b driver.GCPPoint) int { return b.EndTime.Compare(a.EndTime) })
		out = append(out, *s)
	}

	return aggregate(out, q, start)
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

// collectSeries groups the matching points by series and counts the metric
// types the filter selected.
func (m *Mock) collectSeries(
	q *driver.GCPTimeSeriesQuery, clauses []clause, from time.Time,
) (groups map[string]*driver.GCPTimeSeries, types int) {
	groups = map[string]*driver.GCPTimeSeries{}
	matched := map[string]bool{}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for key, data := range m.metrics {
		mtype := key.Namespace + "/" + key.MetricName

		for i := range data {
			s := m.seriesOf(mtype, &data[i])
			if s.project != q.Project || !matchSeries(&s, clauses) {
				continue
			}

			matched[mtype] = true

			if !data[i].Timestamp.Before(from) && !data[i].Timestamp.After(q.EndTime) {
				addPoint(groups, &s, &data[i])
			}
		}
	}

	return groups, len(matched)
}

func checkSeriesQuery(q *driver.GCPTimeSeriesQuery) ([]clause, error) {
	if q.Filter == "" {
		return nil, invalidField(fieldFilter, "a filter naming a metric type is required.")
	}

	clauses, err := parseFilter(q.Filter)
	if err != nil {
		return nil, err
	}

	if err := checkSeriesClauses(clauses); err != nil {
		return nil, err
	}

	return clauses, checkQueryInterval(q)
}

func checkSeriesClauses(clauses []clause) error {
	named := false

	for _, c := range clauses {
		if c.key != keyMetricType && c.key != keyResourceType && !strings.HasPrefix(c.key, keyMetricLabels) &&
			!strings.HasPrefix(c.key, keyResourceLabels) {
			return unsupportedFilterField(c.key)
		}

		named = named || c.key == keyMetricType
	}

	if !named {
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

func matchSeries(s *seriesID, clauses []clause) bool {
	for _, c := range clauses {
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

		if !c.matches(v) {
			return false
		}
	}

	return true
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

	value := d.Value
	p := driver.GCPPoint{StartTime: d.Timestamp, EndTime: d.Timestamp, Value: driver.GCPValue{Double: &value}}

	if g := d.GCP; g != nil {
		p.StartTime = g.StartTime
		if g.ValueType != typeDouble {
			p.Value = driver.GCPValue{Bool: g.BoolValue, Int64: g.Int64Value, String: g.StringValue, Distribution: g.Distribution}
		}
	}

	ts.Points = append(ts.Points, p)
}
