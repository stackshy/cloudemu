package cloudwatch

import (
	"context"
	"sort"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// The cores in this file hold the GetMetricData and DescribeAlarmsForMetric
// logic. The query and the CBOR codecs both call them.

// defaultMaxDatapoints is the GetMetricData datapoint budget per page when
// the caller omits MaxDatapoints.
const defaultMaxDatapoints = 100800

const statusCodePartialData = "PartialData"

// getMetricDataInput is the shared GetMetricData request. The CBOR codec
// decodes straight into it and the query codec fills it from the form.
type getMetricDataInput struct {
	MetricDataQueries []metricDataQueryCBR `cbor:"MetricDataQueries"`
	StartTime         *time.Time           `cbor:"StartTime,omitempty"`
	EndTime           *time.Time           `cbor:"EndTime,omitempty"`
	MaxDatapoints     int                  `cbor:"MaxDatapoints,omitempty"`
	NextToken         string               `cbor:"NextToken,omitempty"`
	ScanBy            string               `cbor:"ScanBy,omitempty"`
}

// metricDataRow is one GetMetricData result row, with points in ScanBy order.
type metricDataRow struct {
	mondriver.MetricDataSeries
	StatusCode string
}

type getMetricDataResult struct {
	Rows      []metricDataRow
	NextToken string
}

func (h *Handler) getMetricDataCore(ctx context.Context, in *getMetricDataInput) (getMetricDataResult, error) {
	querier, ok := h.monitoring.(mondriver.MetricDataQuerier)
	if !ok {
		return getMetricDataResult{}, cerrors.New(cerrors.Unimplemented, "GetMetricData is not supported")
	}

	offset, tokenErr := offsetFromToken(in.NextToken, errInvalidNextToken)

	series, err := querier.QueryMetricData(ctx, &mondriver.MetricDataRequest{
		Queries: toDriverQueries(in.MetricDataQueries), StartTime: timeOrZero(in.StartTime), EndTime: timeOrZero(in.EndTime),
		ScanBy: in.ScanBy, TokenErr: tokenErr,
	})
	if err != nil {
		return getMetricDataResult{}, invalidParameterError(err)
	}

	page, next := pageMetricData(series, offset, in.MaxDatapoints, in.ScanBy != scanByAscending)

	return getMetricDataResult{Rows: page, NextToken: next}, nil
}

// invalidParameterError maps a driver InvalidArgument error to the
// InvalidParameterValue wire error and passes any other error through, also one
// that names its own code.
func invalidParameterError(err error) error {
	if cerrors.IsInvalidArgument(err) && cerrors.ReasonOf(err) == "" {
		return newWireError(errInvalidParameterValue, cerrors.Message(err))
	}

	return err
}

// pointRef locates one datapoint inside the result rows.
type pointRef struct {
	row, idx int
	ts       time.Time
}

// pageMetricData pages by datapoints in time order across all rows, like
// AWS: a descending scan puts the newest points of every row on page 1. The
// token is the offset into that time-ordered list. A row cut off by the page
// end gets StatusCode PartialData. Rows with no points appear on page 1 only.
func pageMetricData(rows []mondriver.MetricDataSeries, offset, budget int, descending bool) (page []metricDataRow, next string) {
	if budget <= 0 {
		budget = defaultMaxDatapoints
	}

	refs := timeOrderedPoints(rows, descending)
	from := min(offset, len(refs))
	to := min(from+budget, len(refs))

	picked := make([][]int, len(rows))
	for _, ref := range refs[from:to] {
		picked[ref.row] = append(picked[ref.row], ref.idx)
	}

	seen := make([]int, len(rows))
	for _, ref := range refs[:to] {
		seen[ref.row]++
	}

	page = make([]metricDataRow, 0, len(rows))

	for r := range rows {
		src := &rows[r]
		if len(src.Timestamps) == 0 {
			if from == 0 {
				page = append(page, metricDataRow{MetricDataSeries: *src, StatusCode: statusCodeComplete})
			}

			continue
		}

		if len(picked[r]) == 0 {
			continue
		}

		page = append(page, pagedRow(src, picked[r], seen[r] < len(src.Timestamps)))
	}

	if to < len(refs) {
		next = encodeOffsetToken(to)
	}

	return page, next
}

// timeOrderedPoints lists every point of every row in ScanBy time order. The
// sort is stable, so ties keep query order and each row keeps its own order.
func timeOrderedPoints(rows []mondriver.MetricDataSeries, descending bool) []pointRef {
	var refs []pointRef

	for r := range rows {
		for i, ts := range rows[r].Timestamps {
			refs = append(refs, pointRef{row: r, idx: i, ts: ts})
		}
	}

	sort.SliceStable(refs, func(i, j int) bool {
		if descending {
			return refs[i].ts.After(refs[j].ts)
		}

		return refs[i].ts.Before(refs[j].ts)
	})

	return refs
}

func pagedRow(src *mondriver.MetricDataSeries, idx []int, partial bool) metricDataRow {
	row := metricDataRow{StatusCode: statusCodeComplete, MetricDataSeries: mondriver.MetricDataSeries{
		ID: src.ID, Label: src.Label,
		Timestamps: make([]time.Time, 0, len(idx)), Values: make([]float64, 0, len(idx)),
	}}

	if partial {
		row.StatusCode = statusCodePartialData
	}

	for _, i := range idx {
		row.Timestamps = append(row.Timestamps, src.Timestamps[i])
		row.Values = append(row.Values, src.Values[i])
	}

	return row
}
