package cloudwatch_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscw "github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
)

// seedGappy puts F/Gap values 4 and 8 at minutes 1 and 4 of a six minute
// window and returns the window. Minutes 0, 2, 3 and 5 have no data.
func seedGappy(t *testing.T, w cwWire) (start, end time.Time) {
	t.Helper()

	start = time.Now().UTC().Truncate(time.Hour).Add(-3 * time.Hour)

	w.put(t, &awscw.PutMetricDataInput{Namespace: aws.String("F/App"), MetricData: []cwtypes.MetricDatum{
		{MetricName: aws.String("Gap"), Value: aws.Float64(4), Timestamp: aws.Time(start.Add(time.Minute)), Dimensions: dims("Host", "a")},
		{MetricName: aws.String("Gap"), Value: aws.Float64(8), Timestamp: aws.Time(start.Add(4 * time.Minute)), Dimensions: dims("Host", "a")},
		{MetricName: aws.String("Gap"), Value: aws.Float64(1), Timestamp: aws.Time(start.Add(time.Minute)), Dimensions: dims("Host", "b")},
	}})

	return start, start.Add(6 * time.Minute)
}

func gapStat(id string) cwtypes.MetricDataQuery {
	return cwtypes.MetricDataQuery{
		Id: aws.String(id), ReturnData: aws.Bool(false),
		MetricStat: &cwtypes.MetricStat{
			Metric: &cwtypes.Metric{Namespace: aws.String("F/App"), MetricName: aws.String("Gap"), Dimensions: dims("Host", "a")},
			Period: aws.Int32(60), Stat: aws.String("Sum"),
		},
	}
}

func exprQuery(id, expr string) cwtypes.MetricDataQuery {
	return cwtypes.MetricDataQuery{Id: aws.String(id), Expression: aws.String(expr)}
}

// FILL, IF and SEARCH evaluate on both protocols. Before, they returned no data.
func TestGetMetricDataFillIfSearch(t *testing.T) {
	for _, p := range cwProtocols() {
		t.Run(p.name, func(t *testing.T) {
			w := p.build(t, nil)
			start, end := seedGappy(t, w)

			get := func(queries ...cwtypes.MetricDataQuery) []cwtypes.MetricDataResult {
				out, code := w.getMetricData(t, &awscw.GetMetricDataInput{
					StartTime: aws.Time(start), EndTime: aws.Time(end), ScanBy: cwtypes.ScanByTimestampAscending,
					MetricDataQueries: append([]cwtypes.MetricDataQuery{gapStat("m1")}, queries...),
				})
				if code != "" {
					t.Fatalf("GetMetricData error %s", code)
				}

				return out.MetricDataResults
			}

			if got := get(exprQuery("e1", "FILL(m1, 0)")); !floatsEqual(got[0].Values, []float64{0, 4, 0, 0, 8, 0}) {
				t.Errorf("FILL 0 = %v", got[0].Values)
			}

			if got := get(exprQuery("e1", "FILL(m1, REPEAT)")); !floatsEqual(got[0].Values, []float64{4, 4, 4, 8, 8}) {
				t.Errorf("FILL REPEAT = %v", got[0].Values)
			}

			if got := get(exprQuery("e1", "FILL(m1, LINEAR)")); !floatsClose(got[0].Values, []float64{4, 16.0 / 3, 20.0 / 3, 8}) {
				t.Errorf("FILL LINEAR = %v", got[0].Values)
			}

			if got := get(exprQuery("e1", "IF(m1 > 5, 100, 1)")); !floatsEqual(got[0].Values, []float64{1, 100}) {
				t.Errorf("IF = %v", got[0].Values)
			}

			got := get(exprQuery("s", `SEARCH('{F/App,Host} MetricName="Gap"', 'Sum', 60)`))
			if len(got) != 2 {
				t.Fatalf("SEARCH rows = %d, want 2 (one per host)", len(got))
			}

			for _, row := range got {
				if aws.ToString(row.Id) != "s" {
					t.Errorf("SEARCH row Id = %s, want s", aws.ToString(row.Id))
				}
			}

			if aws.ToString(got[0].Label) != "Gap a" || aws.ToString(got[1].Label) != "Gap b" {
				t.Errorf("SEARCH labels = %s, %s", aws.ToString(got[0].Label), aws.ToString(got[1].Label))
			}

			sum := get(exprQuery("e1", `SUM(SEARCH('{F/App,Host} MetricName="Gap"', 'Sum', 60))`))
			if !floatsEqual(sum[0].Values, []float64{5, 8}) {
				t.Errorf("SUM(SEARCH) = %v", sum[0].Values)
			}
		})
	}
}

// A bad expression fails the whole request, so no row of a good query is
// returned beside it.
func TestGetMetricDataBadExpressionFailsRequest(t *testing.T) {
	bad := []string{
		"", "(m1 + 1", "NOSUCH(m1)", "FILL(m1)", "m1 + nothere", "AVG(m1)", "SEARCH('{N,A', 'Sum')", "SORT(m1, AVG, ASC)",
	}

	for _, p := range cwProtocols() {
		t.Run(p.name, func(t *testing.T) {
			w := p.build(t, nil)
			start, end := seedGappy(t, w)

			for _, expr := range bad {
				if expr == "" {
					continue
				}

				out, code := w.getMetricData(t, &awscw.GetMetricDataInput{
					StartTime: aws.Time(start), EndTime: aws.Time(end),
					MetricDataQueries: []cwtypes.MetricDataQuery{gapStat("m1"), exprQuery("good", "m1*2"), exprQuery("e1", expr)},
				})

				if code != "ValidationError" || out != nil && len(out.MetricDataResults) != 0 {
					t.Errorf("%q: code = %q, rows = %v, want ValidationError and no rows", expr, code, out)
				}
			}
		})
	}
}

func TestGetMetricDataTooManyQueries(t *testing.T) {
	for _, p := range cwProtocols() {
		t.Run(p.name, func(t *testing.T) {
			w := p.build(t, nil)
			start, end := seedGappy(t, w)

			queries := make([]cwtypes.MetricDataQuery, 0, 501)
			for i := range 501 {
				q := gapStat("m" + strconv.Itoa(i))
				queries = append(queries, q)
			}

			_, code := w.getMetricData(t, &awscw.GetMetricDataInput{
				StartTime: aws.Time(start), EndTime: aws.Time(end), MetricDataQueries: queries,
			})
			if code != "ValidationError" {
				t.Fatalf("501 queries: code = %q, want ValidationError", code)
			}

			_, code = w.getMetricData(t, &awscw.GetMetricDataInput{
				StartTime: aws.Time(start), EndTime: aws.Time(end), MetricDataQueries: queries[:500],
			})
			if code != "" {
				t.Fatalf("500 queries: code = %q, want success", code)
			}
		})
	}
}

// METRICS() returns every MetricStat of the request, with the label of each.
func TestGetMetricDataMetricsFunction(t *testing.T) {
	for _, p := range cwProtocols() {
		t.Run(p.name, func(t *testing.T) {
			w := p.build(t, nil)
			start, end := seedGappy(t, w)

			out, code := w.getMetricData(t, &awscw.GetMetricDataInput{
				StartTime: aws.Time(start), EndTime: aws.Time(end), ScanBy: cwtypes.ScanByTimestampAscending,
				MetricDataQueries: []cwtypes.MetricDataQuery{
					gapStat("errors1"), gapStat("errors2"), gapStat("other"),
					exprQuery("e1", `METRICS("errors")*2`),
				},
			})
			if code != "" {
				t.Fatalf("GetMetricData error %s", code)
			}

			if len(out.MetricDataResults) != 2 {
				t.Fatalf("rows = %d, want 2 (the two errors metrics)", len(out.MetricDataResults))
			}

			if !floatsEqual(out.MetricDataResults[0].Values, []float64{8, 16}) {
				t.Errorf("values = %v", out.MetricDataResults[0].Values)
			}
		})
	}
}

// A metric-math alarm cannot use SEARCH or watch several series.
func TestAlarmRejectsSearchAndArrays(t *testing.T) {
	exprs := []string{
		`SEARCH('{M/App}', 'Sum')`, `SUM(SEARCH('{M/App}', 'Sum'))`, "METRICS()", "FILL(METRICS(), 0)", "NOSUCH(err)", "AVG(err)",
	}

	for _, p := range cwProtocols() {
		t.Run(p.name, func(t *testing.T) {
			w := p.build(t, nil)

			for _, expr := range exprs {
				in := rateAlarmInput("math")
				in.Metrics[2].Expression = aws.String(expr)

				if code := w.putAlarmCode(t, in); code != "ValidationError" {
					t.Errorf("%s: code = %q, want ValidationError", expr, code)
				}
			}

			good := rateAlarmInput("math")
			good.Metrics[2].Expression = aws.String("IF(err > 1, FILL(err, 0), req)")

			if code := w.putAlarmCode(t, good); code != "" {
				t.Errorf("IF/FILL alarm: code = %q, want success", code)
			}
		})
	}
}

func floatsClose(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if d := a[i] - b[i]; d > 1e-9 || d < -1e-9 {
			return false
		}
	}

	return true
}
