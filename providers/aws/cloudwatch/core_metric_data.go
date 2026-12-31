package cloudwatch

import (
	"context"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricmath"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

var (
	_ driver.MetricDataQuerier    = (*Mock)(nil)
	_ driver.MetricWidgetRenderer = (*Mock)(nil)
	_ driver.RecentMetricLister   = (*Mock)(nil)
)

const (
	scanByDescending = "TimestampDescending"
	scanByAscending  = "TimestampAscending"
)

// maxMetricDataQueries is the most MetricDataQuery entries one GetMetricData
// call takes.
const maxMetricDataQueries = 500

// QueryMetricData evaluates every query of one GetMetricData request.
//
//cloudemu:name GetMetricData
func (m *Mock) QueryMetricData(ctx context.Context, req *driver.MetricDataRequest) ([]driver.MetricDataSeries, error) {
	descending, err := scanByIsDescending(req.ScanBy)
	if err != nil {
		return nil, err
	}

	if req.TokenErr != nil {
		return nil, req.TokenErr
	}

	err = m.validateQueryPeriods(req.Queries)
	if err != nil {
		return nil, err
	}

	return m.runQueries(ctx, req.Queries, req.StartTime, req.EndTime, descending)
}

// runQueries checks and evaluates the queries, and returns their series in the
// order of the queries.
func (m *Mock) runQueries(
	ctx context.Context, queries []driver.MetricDataQuery, start, end time.Time, descending bool,
) ([]driver.MetricDataSeries, error) {
	if err := validateMetricDataQueries(queries); err != nil {
		return nil, err
	}

	series, err := m.evaluateMetricData(ctx, queries, start, end)
	if err != nil {
		return nil, err
	}

	out := make([]driver.MetricDataSeries, 0, len(queries))
	for i := range queries {
		out = append(out, metricDataSeries(&queries[i], series[i], descending)...)
	}

	return out, nil
}

// scanByIsDescending validates ScanBy. An empty value means
// TimestampDescending, which is the AWS default.
func scanByIsDescending(scanBy string) (bool, error) {
	switch scanBy {
	case "", scanByDescending:
		return true, nil
	case scanByAscending:
		return false, nil
	default:
		return false, refuse(reasonValidation, "1 validation error detected: Value '"+scanBy+
			"' at 'scanBy' failed to satisfy constraint: Member must satisfy enum value set: [TimestampDescending, TimestampAscending]")
	}
}

// validateMetricDataQueries rejects the whole request when it has too many
// entries or an expression that does not parse or type check.
func validateMetricDataQueries(queries []driver.MetricDataQuery) error {
	if len(queries) > maxMetricDataQueries {
		return refuse(reasonValidation, "1 validation error detected: Value at 'metricDataQueries' failed to satisfy "+
			"constraint: Member must have length less than or equal to "+strconv.Itoa(maxMetricDataQueries))
	}

	if err := metricmath.Validate(queries, metricmath.ValidateOptions{}); err != nil {
		return refuse(reasonValidation, err.Error())
	}

	return nil
}

// validateQueryPeriods checks the MetricStat Period and the optional Period
// of every query, including ones that return no data.
func (m *Mock) validateQueryPeriods(queries []driver.MetricDataQuery) error {
	for i := range queries {
		member := "MetricDataQueries.member." + strconv.Itoa(i+1)

		if ms := queries[i].MetricStat; ms != nil {
			if err := m.ValidatePeriod(member+".MetricStat.Period", ms.Period); err != nil {
				return err
			}
		}

		if p := queries[i].Period; p != 0 {
			if err := m.ValidatePeriod(member+".Period", p); err != nil {
				return err
			}
		}

		if err := m.validateSearchPeriods(queries[i].Expression); err != nil {
			return err
		}
	}

	return nil
}

// validateSearchPeriods checks the period argument of each SEARCH call the
// way GetMetricStatistics checks Period. Reading a found metric already does
// this, so the check makes a search that finds nothing fail the same way.
func (m *Mock) validateSearchPeriods(expr string) error {
	for _, p := range metricmath.SearchPeriods(expr) {
		if err := m.ValidatePeriod("Period", periodInt(p)); err != nil {
			return err
		}
	}

	return nil
}

// periodInt converts a period argument to an int, clamping values past the
// int range so the conversion is the same on every platform.
func periodInt(p float64) int {
	switch {
	case p >= math.MaxInt64:
		return math.MaxInt64
	case p <= math.MinInt64:
		return math.MinInt64
	default:
		return int(p)
	}
}

// evaluateMetricData returns the series of each query of one GetMetricData
// call, none for a query with ReturnData=false. A band trains on the two
// weeks before start as well.
func (m *Mock) evaluateMetricData(
	ctx context.Context, queries []driver.MetricDataQuery, start, end time.Time,
) ([][]metricmath.LabeledSeries, error) {
	cfg := metricmath.BandConfig{
		History:  m.metricFetcher(ctx, start.Add(-metricmath.TrainingWindow), end),
		Excluded: m.BandExclusions,
	}

	// Several SEARCH expressions in one request list the metrics once.
	var (
		listed []driver.MetricIdentifier
		lerr   error
		done   bool
	)

	search := func() ([]driver.MetricIdentifier, error) {
		if !done {
			listed, lerr = m.ListMetricsActive(ctx, listMetricsSpan)
			done = true
		}

		return listed, lerr
	}

	return metricmath.Evaluate(&metricmath.Input{
		Queries: queries, Fetch: m.metricFetcher(ctx, start, end), Start: start, End: end, Band: cfg, Search: search,
	})
}

// metricFetcher reads one metric from the monitoring driver over [start, end).
func (m *Mock) metricFetcher(ctx context.Context, start, end time.Time) metricmath.Fetcher {
	return func(ms *driver.MetricStat, period int) (metricmath.Series, error) {
		res, err := m.GetMetricData(ctx, driver.GetMetricInput{
			Namespace:  ms.Namespace,
			MetricName: ms.MetricName,
			Dimensions: ms.Dimensions,
			StartTime:  start,
			EndTime:    end,
			Period:     period,
			Stat:       ms.Stat,
			Unit:       ms.Unit,
		})
		if err != nil || res == nil {
			return metricmath.Series{}, err
		}

		return metricmath.Series{Timestamps: res.Timestamps, Values: res.Values}, nil
	}
}

// metricDataSeries returns the result rows of one query, one per series, all
// with the query's Id. A band has two, the lower edge and then the upper
// edge. An array such as METRICS() or SEARCH() has any number.
func metricDataSeries(q *driver.MetricDataQuery, series []metricmath.LabeledSeries, descending bool) []driver.MetricDataSeries {
	rows := make([]driver.MetricDataSeries, 0, len(series))

	for _, ls := range series {
		row := orderedSeries(q, ls.Series, descending)
		if ls.Label != "" {
			row.Label = ls.Label
		}

		rows = append(rows, row)
	}

	return rows
}

// orderedSeries copies the series in ScanBy order. It copies because the
// series of one evaluation may share memory.
func orderedSeries(q *driver.MetricDataQuery, series metricmath.Series, descending bool) driver.MetricDataSeries {
	n := len(series.Timestamps)

	order := make([]int, n)
	for i := range order {
		order[i] = i
	}

	sort.SliceStable(order, func(i, j int) bool {
		a, b := series.Timestamps[order[i]], series.Timestamps[order[j]]
		if descending {
			return a.After(b)
		}

		return a.Before(b)
	})

	row := driver.MetricDataSeries{
		ID: q.ID, Label: metricDataLabel(q),
		Timestamps: make([]time.Time, n), Values: make([]float64, n),
	}

	for i, j := range order {
		row.Timestamps[i] = series.Timestamps[j].UTC()
		row.Values[i] = series.Values[j]
	}

	return row
}

// metricDataLabel resolves the response label for a query: the caller-supplied
// Label, else the metric name for a MetricStat query, else the query Id.
func metricDataLabel(q *driver.MetricDataQuery) string {
	if q.Label != "" {
		return q.Label
	}

	if q.MetricStat != nil {
		return q.MetricStat.MetricName
	}

	return q.ID
}
