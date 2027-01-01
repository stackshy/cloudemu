package monitoring

import (
	"context"
	"maps"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	// defaultPeriod is the aggregation interval, in seconds, applied when a
	// query names none.
	defaultPeriod = 60
	// minResolution is the finest interval real OCI aggregates at, and the one
	// the store keeps data at; a finer one is a query OCI answers with a 400
	// rather than an empty result.
	minResolution   = time.Minute
	defaultLookback = 3 * time.Hour
)

// Metric shape limits real OCI enforces on PostMetricData, in characters.
const (
	maxNamespaceLength = 255
	maxNameLength      = 255
	maxDimensionLength = 256
)

// maxMetricDataEntries is the number of metricData objects real OCI accepts in
// one PostMetricData call.
const maxMetricDataEntries = 50

// The compartment and the resource group are part of a series' identity. The
// store keeps them as dimensions whose names no caller can use, because a
// dimension key holds no period.
const (
	compartmentDimension   = ".compartmentId"
	resourceGroupDimension = ".resourceGroup"
)

// metricSeries describes one stored series: a compartment, namespace, resource
// group, name and dimension set. Its data is in the store under key.
type metricSeries struct {
	key           metricstore.SeriesKey
	resourceGroup string
	dimensions    map[string]string
}

// PostMetricData records metric data points against a compartment.
func (m *Mock) PostMetricData(_ context.Context, compartmentID, resourceGroup string, data []driver.MetricDatum) error {
	return m.postMetricData(compartmentID, resourceGroup, data, metricstore.OriginAPI)
}

// PostOCIMetricData implements driver.OCIMetricWriter.
func (m *Mock) PostOCIMetricData(_ context.Context, entries []driver.OCIMetricData) error {
	if len(entries) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "metricData is required")
	}

	if len(entries) > maxMetricDataEntries {
		return cerrors.Newf(cerrors.InvalidArgument, "metricData holds %d entries, more than the %d one request accepts",
			len(entries), maxMetricDataEntries)
	}

	for i := range entries {
		e := &entries[i]

		if e.CompartmentID == "" {
			return cerrors.New(cerrors.InvalidArgument, "compartmentId is required on every metricData entry")
		}

		if err := m.postMetricData(e.CompartmentID, e.ResourceGroup, e.Data, metricstore.OriginAPI); err != nil {
			return err
		}
	}

	return nil
}

// PostServiceMetricData records a sibling OCI service's own metrics against a
// compartment. Unlike PostMetricData it admits the oci_ namespaces Oracle
// reserves for service metrics, which only the service itself produces, and has
// no PostMetricData limits.
func (m *Mock) PostServiceMetricData(_ context.Context, compartmentID string, data []driver.MetricDatum) error {
	return m.postMetricData(compartmentID, "", data, metricstore.OriginInternal)
}

// postMetricData records metric data points and evaluates the alarms on the
// compartment. A caller's data has OCI's limits and may not use the oci_
// namespaces; a sibling service's may.
func (m *Mock) postMetricData(
	compartmentID, resourceGroup string, data []driver.MetricDatum, origin metricstore.Origin,
) error {
	if compartmentID == "" {
		return cerrors.New(cerrors.InvalidArgument, "compartmentId is required")
	}

	if len(data) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "metric data is required")
	}

	for i := range data {
		if err := validateDatum(&data[i], origin == metricstore.OriginInternal); err != nil {
			return err
		}
	}

	if origin == metricstore.OriginAPI {
		if err := m.metrics.CheckOCIPut(data); err != nil {
			return err
		}
	}

	now := m.opts.Clock.Now().UTC()

	for i := range data {
		m.store(compartmentID, resourceGroup, &data[i], now, origin)
	}

	m.evaluateAlarms(compartmentID, now)

	return nil
}

// ListOCIMetrics returns the metric identities recorded in a compartment.
func (m *Mock) ListOCIMetrics(
	_ context.Context, compartmentID string, filter driver.OCIMetricFilter,
) ([]driver.OCIMetric, error) {
	if compartmentID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "compartmentId is required")
	}

	selected := m.selectSeries(compartmentID, filter, nil)
	out := make([]driver.OCIMetric, 0, len(selected))

	for _, s := range selected {
		out = append(out, driver.OCIMetric{
			CompartmentID: compartmentID,
			Namespace:     s.key.Namespace,
			ResourceGroup: s.resourceGroup,
			Name:          s.key.Name,
			Dimensions:    s.dimensions,
		})
	}

	return out, nil
}

// SummarizeOCIMetrics aggregates each series matching the query into datapoints
// spaced by the query's resolution. The start is rounded down to the minute, the
// resolution of the stored data.
//
//nolint:gocritic // hugeParam: query is the request in full.
func (m *Mock) SummarizeOCIMetrics(
	_ context.Context, compartmentID string, query driver.OCIMetricQuery,
) ([]driver.OCIMetric, error) {
	if compartmentID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "compartmentId is required")
	}

	if err := ocierr.Required("query", query.Query); err != nil {
		return nil, err
	}

	sel, err := parseSelector(query.Query)
	if err != nil {
		return nil, err
	}

	step, err := resolutionOf(sel.interval, query.Resolution)
	if err != nil {
		return nil, err
	}

	filter := driver.OCIMetricFilter{
		Namespace:     query.Namespace,
		ResourceGroup: query.ResourceGroup,
		Name:          sel.metricName,
		Dimensions:    query.Dimensions,
	}

	start, end := m.window(query.StartTime, query.EndTime)
	start = start.Truncate(minResolution)
	selected := m.selectSeries(compartmentID, filter, sel.dimensions)
	out := make([]driver.OCIMetric, 0, len(selected))

	for _, s := range selected {
		stamps, values := aggregate(m.metrics.Query(s.key, start, end, step), start, step, sel.stat)
		if len(stamps) == 0 {
			continue
		}

		out = append(out, driver.OCIMetric{
			CompartmentID: compartmentID,
			Namespace:     s.key.Namespace,
			ResourceGroup: s.resourceGroup,
			Name:          s.key.Name,
			Dimensions:    s.dimensions,
			Resolution:    resolutionLabel(step),
			Timestamps:    stamps,
			Values:        values,
		})
	}

	return out, nil
}

// store adds one datum to its series. A datum without a timestamp is of now.
func (m *Mock) store(compartmentID, resourceGroup string, d *driver.MetricDatum, now time.Time, origin metricstore.Origin) {
	stored := *d
	if stored.Timestamp.IsZero() {
		stored.Timestamp = now
	}

	stored.Dimensions = maps.Clone(d.Dimensions)
	if stored.Dimensions == nil {
		stored.Dimensions = map[string]string{}
	}

	stored.Dimensions[compartmentDimension] = compartmentID
	if resourceGroup != "" {
		stored.Dimensions[resourceGroupDimension] = resourceGroup
	}

	m.metrics.Put(&stored, origin)
}

// selectSeries returns the series in a compartment matching the filter and
// every dimension predicate a query's selector carried.
func (m *Mock) selectSeries(
	compartmentID string, filter driver.OCIMetricFilter, preds []dimensionPredicate,
) []metricSeries {
	place := map[string]string{compartmentDimension: compartmentID}
	if filter.ResourceGroup != "" {
		place[resourceGroupDimension] = filter.ResourceGroup
	}

	var out []metricSeries

	for _, found := range m.metrics.Match(filter.Namespace, filter.Name, place) {
		s := metricSeries{key: found.Key, resourceGroup: found.Dimensions[resourceGroupDimension], dimensions: found.Dimensions}
		delete(s.dimensions, compartmentDimension)
		delete(s.dimensions, resourceGroupDimension)

		if s.matchesDimensions(filter.Dimensions, preds) {
			out = append(out, s)
		}
	}

	return out
}

// window fills in the time range OCI defaults to when a caller omits one.
func (m *Mock) window(start, end time.Time) (from, to time.Time) {
	if end.IsZero() {
		end = m.opts.Clock.Now().UTC()
	}

	if start.IsZero() {
		start = end.Add(-defaultLookback)
	}

	return start, end
}

// matchesDimensions tests a series against a filter's equality dimensions and
// a selector's predicates, both of which must hold.
func (s *metricSeries) matchesDimensions(dimensions map[string]string, preds []dimensionPredicate) bool {
	for k, v := range dimensions {
		if s.dimensions[k] != v {
			return false
		}
	}

	for i := range preds {
		if !preds[i].matches(s.dimensions) {
			return false
		}
	}

	return true
}

// resolutionOf returns the interval a summarize query aggregates by, preferring
// an explicit resolution over the selector's own. Anything finer than
// minResolution is a query real OCI refuses, so this one refuses it too.
func resolutionOf(interval time.Duration, resolution string) (time.Duration, error) {
	step := interval
	if resolution != "" {
		step = alarmDuration(resolution)
	}

	if step < minResolution {
		return 0, cerrors.Newf(cerrors.InvalidArgument,
			"resolution %s is finer than OCI's %s minimum", step, resolutionLabel(minResolution))
	}

	return step, nil
}

// validateDatum rejects a data point real OCI would reject. Namespace and
// dimension shapes are checked; the metadata is not. The limits of a call are
// in metricstore.Store.CheckOCIPut.
func validateDatum(d *driver.MetricDatum, allowReserved bool) error {
	switch {
	case d.Namespace == "":
		return cerrors.New(cerrors.InvalidArgument, "namespace is required")
	case len(d.Namespace) > maxNamespaceLength:
		return cerrors.Newf(cerrors.InvalidArgument, "namespace exceeds %d characters", maxNamespaceLength)
	case !validNamespace(d.Namespace):
		return cerrors.Newf(cerrors.InvalidArgument,
			"namespace %q must start with a letter and hold only letters, digits and underscores", d.Namespace)
	case !allowReserved && reservedNamespace(d.Namespace):
		return cerrors.Newf(cerrors.InvalidArgument, "namespace %q uses a prefix Oracle reserves", d.Namespace)
	case d.MetricName == "":
		return cerrors.New(cerrors.InvalidArgument, "metric name is required")
	case len(d.MetricName) > maxNameLength:
		return cerrors.Newf(cerrors.InvalidArgument, "metric name exceeds %d characters", maxNameLength)
	}

	return validateDimensions(d.Dimensions)
}

// validateDimensions enforces OCI's dimension key and value shapes. A key
// excludes periods and spaces; neither key nor value may be empty.
func validateDimensions(dimensions map[string]string) error {
	for k, v := range dimensions {
		switch {
		case k == "" || v == "":
			return cerrors.New(cerrors.InvalidArgument, "dimension keys and values must not be empty")
		case len(k) > maxDimensionLength || len(v) > maxDimensionLength:
			return cerrors.Newf(cerrors.InvalidArgument, "dimension %q exceeds %d characters", k, maxDimensionLength)
		case strings.ContainsAny(k, ". "):
			return cerrors.Newf(cerrors.InvalidArgument, "dimension key %q must not hold a period or a space", k)
		}
	}

	return nil
}

// validNamespace reports OCI's namespace shape: a letter, then letters, digits
// or underscores.
func validNamespace(s string) bool {
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case i > 0 && (r == '_' || (r >= '0' && r <= '9')):
		default:
			return false
		}
	}

	return true
}

// reservedNamespace reports the prefixes OCI keeps for its own service metrics.
func reservedNamespace(s string) bool {
	lower := strings.ToLower(s)

	return strings.HasPrefix(lower, "oci_") || strings.HasPrefix(lower, "oracle_")
}

// aggregate reduces the data of each period since start with stat. The data is
// sorted, as the store returns it, so a period's data is a contiguous run. A step
// of zero or less has no periods, so it becomes the default one.
func aggregate(data []driver.MetricDatum, start time.Time, step time.Duration, stat string) (stamps []time.Time, values []float64) {
	if step <= 0 {
		step = defaultPeriod * time.Second
	}

	stamps = make([]time.Time, 0)
	values = make([]float64, 0)

	for from := 0; from < len(data); {
		period := data[from].Timestamp.Sub(start) / step

		to := from + 1
		for to < len(data) && data[to].Timestamp.Sub(start)/step == period {
			to++
		}

		if v, ok := alarmeval.StatValue(data[from:to], stat); ok {
			stamps = append(stamps, start.Add(period*step).UTC())
			values = append(values, v)
		}

		from = to
	}

	return stamps, values
}

// mergeSeries flattens summarized series into the portable single result.
func mergeSeries(metrics []driver.OCIMetric) *driver.MetricDataResult {
	result := &driver.MetricDataResult{Timestamps: []time.Time{}, Values: []float64{}}

	for i := range metrics {
		result.Timestamps = append(result.Timestamps, metrics[i].Timestamps...)
		result.Values = append(result.Values, metrics[i].Values...)
	}

	return result
}
