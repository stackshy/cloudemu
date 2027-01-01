package monitoring

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	maxSeriesPerWrite = 200
	maxPointAge       = 25 * time.Hour
	maxPointLead      = 5 * time.Minute
	autoDescription   = "Auto created custom metric."
)

func splitMetricType(t string) (namespace, metricName string) {
	namespace, metricName, _ = strings.Cut(t, "/")

	return namespace, metricName
}

// GCPWriteTimeSeries writes one point to each series. Valid series are stored
// even when others fail, and every failure is reported.
func (m *Mock) GCPWriteTimeSeries(ctx context.Context, project string, series []driver.GCPTimeSeries) error {
	if len(series) == 0 {
		return invalidField("timeSeries", "at least one time series is required.")
	}

	if len(series) > maxSeriesPerWrite {
		return invalidField("timeSeries", "at most %d time series are allowed per request.", maxSeriesPerWrite)
	}

	var failures []string

	updated := map[metricstore.Metric]bool{}
	seen := map[string]bool{}
	own := m.labelsOf(project, series)

	m.gcpMu.Lock()

	for i := range series {
		ns, metric := splitMetricType(series[i].MetricType)

		if err := m.writeSeriesLocked(project, &series[i], own, seen); err != nil {
			failures = append(failures, cerrors.Message(err)+": timeSeries["+strconv.Itoa(i)+"]")

			continue
		}

		updated[metricstore.Metric{Namespace: ns, Name: metric}] = true
	}

	m.gcpMu.Unlock()

	m.evaluateMetricAlarms(ctx, updated)

	if len(failures) > 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "One or more TimeSeries could not be written: %s",
			strings.Join(failures, "; "))
	}

	return nil
}

// labelsOf returns the values of the project_id label in series that stand for
// project: none, its ID or its number. It runs before gcpMu is taken: the lookup
// asks Resource Manager.
func (m *Mock) labelsOf(project string, series []driver.GCPTimeSeries) map[string]bool {
	own := map[string]bool{"": true, project: true}

	for i := range series {
		p := series[i].ResourceLabels[labelProject]
		if !own[p] && scope.ByProjectID("projects/"+p, m.projectID) == "projects/"+project {
			own[p] = true
		}
	}

	return own
}

func (m *Mock) writeSeriesLocked(project string, s *driver.GCPTimeSeries, own, seen map[string]bool) error {
	if err := checkSeriesShape(s); err != nil {
		return err
	}

	if p := s.ResourceLabels[labelProject]; !own[p] {
		return invalidField("resource.labels.project_id", "%q does not match the project %q of the request.", p, project)
	}

	point := s.Points[0]
	name := descriptorName(project, s.MetricType)

	kind, valueType, err := m.seriesTypes(name, s)
	if err != nil {
		return err
	}

	start, err := m.checkInterval(kind, point.StartTime, point.EndTime)
	if err != nil {
		return err
	}

	sid := writtenID(project, s, kind, valueType)
	id := sid.key()

	if seen[id] {
		return cerrors.Newf(cerrors.InvalidArgument, "Duplicate TimeSeries encountered in the request")
	}

	seen[id] = true

	datum := newDatum(&sid, s, start)
	if err := m.metrics.PutCloudMonitoringPoint(&datum); err != nil {
		return err
	}

	m.upsertAutoDescriptor(name, project, s, kind, valueType)

	return nil
}

// seriesTypes returns the metric kind and value type of a write, checked
// against the metric's descriptor when it has one.
func (m *Mock) seriesTypes(name string, s *driver.GCPTimeSeries) (kind, valueType string, err error) {
	valueType = valueTypeOf(&s.Points[0].Value)
	if s.ValueType != "" && s.ValueType != valueType {
		return "", "", cerrors.Newf(cerrors.InvalidArgument,
			"Value type %s does not match the point value type %s", s.ValueType, valueType)
	}

	kind = s.MetricKind
	desc, exists := m.resources.Get(name)

	if !exists {
		if kind == kindDelta {
			return "", "", cerrors.New(cerrors.InvalidArgument, "Metric kind DELTA is not supported for user-written metrics")
		}

		return cmp.Or(kind, kindGauge), valueType, nil
	}

	kind = cmp.Or(kind, str(desc.Doc, fieldMetricKind))

	if want := str(desc.Doc, fieldValueType); want != valueType {
		return "", "", cerrors.Newf(cerrors.InvalidArgument, "Value type for metric %s must be %s, but is %s.",
			s.MetricType, want, valueType)
	}

	if want := str(desc.Doc, fieldMetricKind); want != kind {
		return "", "", cerrors.Newf(cerrors.InvalidArgument, "Metric kind for metric %s must be %s, but is %s.",
			s.MetricType, want, kind)
	}

	return kind, valueType, nil
}

func checkSeriesShape(s *driver.GCPTimeSeries) error {
	switch {
	case s.MetricType == "":
		return invalidField("metric.type", "a metric type is required.")
	case !userMetric(s.MetricType):
		return invalidField("metric.type", "%q is not a metric users can write to.", s.MetricType)
	case s.ResourceType == "":
		return invalidField("resource.type", "a monitored resource type is required.")
	case len(s.Points) != 1:
		return invalidField("points", "exactly one point must be written per time series.")
	case valueTypeOf(&s.Points[0].Value) == "":
		return invalidField("points[0].value", "a value is required.")
	case len(s.MetricLabels) > maxLabels:
		return invalidField("metric.labels", "at most %d labels are allowed.", maxLabels)
	}

	for k, v := range s.MetricLabels {
		if len(k) > maxLabelKey || len(v) > maxLabelValue {
			return invalidField("metric.labels", "label %.40q is too long.", k)
		}
	}

	return checkDistribution(s.Points[0].Value.Distribution)
}

func valueTypeOf(v *driver.GCPValue) string {
	switch {
	case v.Double != nil:
		return typeDouble
	case v.Int64 != nil:
		return typeInt64
	case v.Bool != nil:
		return typeBool
	case v.String != nil:
		return typeString
	case v.Distribution != nil:
		return typeDistribution
	default:
		return ""
	}
}

// checkInterval applies the per-kind interval rules and returns the start time.
func (m *Mock) checkInterval(kind string, start, end time.Time) (time.Time, error) {
	const field = "points[0].interval"

	now := m.opts.Clock.Now()

	switch {
	case end.IsZero():
		return start, invalidField(field+".end_time", "an end time is required.")
	case end.Before(now.Add(-maxPointAge)):
		return start, invalidField(field+".end_time", "data points cannot be written more than 25h in the past.")
	case end.After(now.Add(maxPointLead)):
		return start, invalidField(field+".end_time", "data points cannot be written more than 5m in the future.")
	}

	if kind == kindGauge {
		if start.IsZero() || start.Equal(end) {
			return end, nil
		}

		return start, invalidField(field+".start_time", "the start time of a GAUGE point must equal its end time.")
	}

	if start.IsZero() || !start.Before(end) {
		return start, invalidField(field+".start_time", "a %s point needs a start time before its end time.", kind)
	}

	return start, nil
}

// writtenID is the identity of the series a write names. Its resource has the
// project of the request when it names none.
func writtenID(project string, s *driver.GCPTimeSeries, kind, valueType string) seriesID {
	resLabels := maps.Clone(s.ResourceLabels)
	if resLabels == nil {
		resLabels = map[string]string{}
	}

	if resLabels[labelProject] == "" {
		resLabels[labelProject] = project
	}

	return seriesID{
		project: project, metricType: s.MetricType, metricLabels: s.MetricLabels,
		resourceType: s.ResourceType, resourceLabels: resLabels, metricKind: kind, valueType: valueType,
	}
}

func newDatum(id *seriesID, s *driver.GCPTimeSeries, start time.Time) driver.MetricDatum {
	p := s.Points[0]
	ns, metric := splitMetricType(s.MetricType)
	d := driver.MetricDatum{
		Namespace: ns, MetricName: metric, Unit: s.Unit, Dimensions: storedDims(id), Timestamp: p.EndTime,
		GCP: &driver.GCPPointMeta{
			StartTime: start, BoolValue: p.Value.Bool, Int64Value: p.Value.Int64,
			StringValue: p.Value.String, Distribution: p.Value.Distribution,
		},
	}

	switch {
	case p.Value.Double != nil:
		d.Value = *p.Value.Double
	case p.Value.Int64 != nil:
		d.Value = float64(*p.Value.Int64)
	case p.Value.Bool != nil && *p.Value.Bool:
		d.Value = 1
	case p.Value.Distribution != nil:
		d.Value, _ = num(p.Value.Distribution, "mean")
	}

	return d
}

// upsertAutoDescriptor creates the descriptor of a metric written for the first
// time and adds any new label keys to an existing one.
func (m *Mock) upsertAutoDescriptor(name, project string, s *driver.GCPTimeSeries, kind, valueType string) {
	doc := map[string]any{
		fieldName: name, fieldType: s.MetricType, fieldMetricKind: kind, fieldValueType: valueType,
		fieldDescription: autoDescription,
	}
	if s.Unit != "" {
		doc["unit"] = s.Unit
	}

	_, seq := nextID()

	if cur, ok := m.resources.Get(name); ok {
		doc, seq = cloneDoc(cur.Doc), cur.Seq
	}

	known := map[string]bool{}
	labels := list(doc, fieldLabels)

	for _, l := range labels {
		if label, ok := l.(map[string]any); ok {
			known[str(label, "key")] = true
		}
	}

	var added []string

	for _, k := range slices.Sorted(maps.Keys(s.MetricLabels)) {
		if !known[k] {
			added = append(added, k)
		}
	}

	if labels = append(labels, labelDescriptors(added)...); len(labels) > 0 {
		doc[fieldLabels] = labels
	}

	m.resources.Set(name, &resource{Kind: driver.GCPMetricDescriptors, Parent: projectsPrefix + project, Seq: seq, Doc: doc})
}
