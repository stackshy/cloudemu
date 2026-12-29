package cloudwatch

import (
	"context"
	"sort"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// The cores in this file hold the ListMetrics and GetMetricStatistics logic.
// Both the query and the CBOR codecs call them, so the two protocols cannot
// drift apart again.

// listMetricsPageSize is the number of metrics AWS returns per ListMetrics page.
const listMetricsPageSize = 500

type dimensionFilterCBR struct {
	Name  string `cbor:"Name"`
	Value string `cbor:"Value,omitempty"`
}

// listMetricsInput is the shared ListMetrics request. The CBOR codec decodes
// straight into it and the query codec fills it from the form.
type listMetricsInput struct {
	Namespace      string               `cbor:"Namespace,omitempty"`
	MetricName     string               `cbor:"MetricName,omitempty"`
	Dimensions     []dimensionFilterCBR `cbor:"Dimensions,omitempty"`
	NextToken      string               `cbor:"NextToken,omitempty"`
	RecentlyActive string               `cbor:"RecentlyActive,omitempty"`
}

// ListMetrics visibility windows from API_ListMetrics. A metric that has not
// had data for two weeks is not listed. RecentlyActive=PT3H, its only valid
// value, narrows that to three hours.
const (
	recentlyActivePT3H = "PT3H"
	recentlyActiveSpan = 3 * time.Hour
	listMetricsSpan    = 14 * 24 * time.Hour
)

// listMetricsWindow is how far back a series must have had data to be
// listed.
func listMetricsWindow(recentlyActive string) (time.Duration, error) {
	switch recentlyActive {
	case "":
		return listMetricsSpan, nil
	case recentlyActivePT3H:
		return recentlyActiveSpan, nil
	default:
		return 0, newWireError(errInvalidParameterValue, "The parameter RecentlyActive must be a value in the set [PT3H].")
	}
}

type listMetricsResult struct {
	Metrics   []mondriver.MetricIdentifier
	NextToken string
}

func (h *Handler) listMetricsCore(ctx context.Context, in listMetricsInput) (listMetricsResult, error) {
	// ListMetrics documents only InvalidParameterValue, not InvalidNextToken.
	offset, err := offsetFromToken(in.NextToken, errInvalidParameterValue)
	if err != nil {
		return listMetricsResult{}, err
	}

	within, err := listMetricsWindow(in.RecentlyActive)
	if err != nil {
		return listMetricsResult{}, err
	}

	rows, err := h.allMetricRows(ctx, within)
	if err != nil {
		return listMetricsResult{}, err
	}

	matched := filterMetricRows(rows, in)
	sort.SliceStable(matched, func(i, j int) bool {
		return metricRowKey(matched[i]) < metricRowKey(matched[j])
	})

	from, to, next := pageWindow(len(matched), offset, listMetricsPageSize)

	res := listMetricsResult{Metrics: matched[from:to]}
	if next > 0 {
		res.NextToken = encodeOffsetToken(next)
	}

	return res, nil
}

// metricRowKey gives a stable sort key so pages do not shift between calls.
func metricRowKey(m mondriver.MetricIdentifier) string {
	parts := make([]string, 0, len(m.Dimensions))
	for k, v := range m.Dimensions {
		parts = append(parts, k+"="+v)
	}

	sort.Strings(parts)

	return m.Namespace + "\x00" + m.MetricName + "\x00" + strings.Join(parts, ",")
}

func filterMetricRows(rows []mondriver.MetricIdentifier, in listMetricsInput) []mondriver.MetricIdentifier {
	out := make([]mondriver.MetricIdentifier, 0, len(rows))

	for _, row := range rows {
		if in.Namespace != "" && row.Namespace != in.Namespace {
			continue
		}

		if in.MetricName != "" && row.MetricName != in.MetricName {
			continue
		}

		if !rowMatchesDimensionFilters(row.Dimensions, in.Dimensions) {
			continue
		}

		out = append(out, row)
	}

	return out
}

// rowMatchesDimensionFilters follows the AWS DimensionFilter rules. A filter
// with a Value needs an exact match. A filter with only a Name needs that
// dimension to exist. Extra dimensions on the metric are fine.
func rowMatchesDimensionFilters(have map[string]string, filters []dimensionFilterCBR) bool {
	for _, f := range filters {
		v, ok := have[f.Name]
		if !ok {
			return false
		}

		if f.Value != "" && v != f.Value {
			return false
		}
	}

	return true
}

// detailedMetricLister is the AWS-local capability that enumerates every metric
// with its namespace, backing a namespace-less ListMetrics. The shared
// Monitoring interface only lists names within a single namespace.
type detailedMetricLister interface {
	ListMetricsDetailed(ctx context.Context) ([]mondriver.MetricIdentifier, error)
}

// activeMetricLister is the AWS-local capability that lists only the metrics
// that had data put within a recent span.
type activeMetricLister interface {
	ListMetricsActive(ctx context.Context, within time.Duration) ([]mondriver.MetricIdentifier, error)
}

// allMetricRows lists the metrics that had data within the span. It falls
// back to every metric when the provider keeps no receipt times, and to the
// names-only driver list when it cannot enumerate dimensions.
func (h *Handler) allMetricRows(ctx context.Context, within time.Duration) ([]mondriver.MetricIdentifier, error) {
	if al, ok := h.monitoring.(activeMetricLister); ok {
		return al.ListMetricsActive(ctx, within)
	}

	if dl, ok := h.monitoring.(detailedMetricLister); ok {
		return dl.ListMetricsDetailed(ctx)
	}

	names, err := h.monitoring.ListMetrics(ctx, "")
	if err != nil {
		return nil, err
	}

	out := make([]mondriver.MetricIdentifier, 0, len(names))
	for _, name := range names {
		out = append(out, mondriver.MetricIdentifier{MetricName: name})
	}

	return out, nil
}

// getMetricStatisticsInput is the shared GetMetricStatistics request. The
// CBOR codec decodes straight into it and the query codec fills it from the form.
type getMetricStatisticsInput struct {
	Namespace  string         `cbor:"Namespace"`
	MetricName string         `cbor:"MetricName"`
	StartTime  *time.Time     `cbor:"StartTime,omitempty"`
	EndTime    *time.Time     `cbor:"EndTime,omitempty"`
	Period     int            `cbor:"Period"`
	Statistics []string       `cbor:"Statistics,omitempty"`
	Dimensions []dimensionCBR `cbor:"Dimensions,omitempty"`
	Unit       string         `cbor:"Unit,omitempty"`

	ExtendedStatistics []string `cbor:"ExtendedStatistics,omitempty"`
}

func (h *Handler) getMetricStatisticsCore(
	ctx context.Context, in *getMetricStatisticsInput,
) ([]mondriver.MetricStatistics, error) {
	reader, ok := h.monitoring.(mondriver.MetricStatisticsReader)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "GetMetricStatistics is not supported")
	}

	points, err := reader.GetMetricStatistics(ctx, &mondriver.MetricStatisticsInput{
		Namespace: in.Namespace, MetricName: in.MetricName, Dimensions: toDimensionMap(in.Dimensions),
		StartTime: timeOrZero(in.StartTime), EndTime: timeOrZero(in.EndTime), Period: in.Period, Unit: in.Unit,
		Statistics: in.Statistics, ExtendedStatistics: in.ExtendedStatistics,
	})

	return points, invalidParameterError(err)
}

func (h *Handler) putMetricDataCore(ctx context.Context, in *putMetricDataInput) error {
	data := make([]mondriver.MetricDatum, 0, len(in.MetricData))

	for i := range in.MetricData {
		data = append(data, toMetricDatum(in.Namespace, &in.MetricData[i]))
	}

	return invalidParameterError(h.monitoring.PutMetricData(ctx, data))
}

// toMetricDatum leaves Timestamp zero when the request has none; the provider
// stamps the receive time.
func toMetricDatum(namespace string, d *putMetricDatumCBR) mondriver.MetricDatum {
	datum := mondriver.MetricDatum{
		Namespace:  namespace,
		MetricName: d.MetricName,
		Value:      d.Value,
		Unit:       d.Unit,
		Dimensions: toDimensionMap(d.Dimensions),
		Values:     d.Values,
		Counts:     d.Counts,
	}

	if d.Timestamp != nil {
		datum.Timestamp = *d.Timestamp
	}

	if s := d.StatisticValues; s != nil {
		datum.StatisticValues = &mondriver.StatisticSet{
			SampleCount: s.SampleCount, Sum: s.Sum, Minimum: s.Minimum, Maximum: s.Maximum,
		}
	}

	return datum
}
