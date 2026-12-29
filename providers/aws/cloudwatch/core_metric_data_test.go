package cloudwatch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func requireRefusal(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want one with %q", err, want)
	}
}

func TestQueryMetricData(t *testing.T) {
	m := newTestMock()
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	metric := driver.MetricStat{Namespace: "N", MetricName: "M", Period: 60, Stat: "Sum"}

	requireNoError(t, m.PutMetricData(context.Background(), []driver.MetricDatum{
		{Namespace: "N", MetricName: "M", Value: 1, Timestamp: now.Add(-2 * time.Minute)},
		{Namespace: "N", MetricName: "M", Value: 2, Timestamp: now.Add(-time.Minute)},
	}))

	query := func(scanBy string) []driver.MetricDataSeries {
		out, err := m.QueryMetricData(context.Background(), &driver.MetricDataRequest{
			Queries: []driver.MetricDataQuery{{ID: "a", MetricStat: &metric}}, StartTime: now.Add(-time.Hour), EndTime: now, ScanBy: scanBy,
		})
		requireNoError(t, err)

		if len(out) != 1 || len(out[0].Values) != 2 {
			t.Fatalf("ScanBy %q = %+v, want one series of two points", scanBy, out)
		}

		return out
	}

	assertEqual(t, 2.0, query("")[0].Values[0])
	assertEqual(t, 2.0, query("TimestampDescending")[0].Values[0])
	assertEqual(t, 1.0, query("TimestampAscending")[0].Values[0])
}

func TestQueryMetricDataRefusals(t *testing.T) {
	bad := driver.MetricStat{Namespace: "N", MetricName: "M", Period: 7, Stat: "Sum"}

	for _, tc := range []struct {
		req  driver.MetricDataRequest
		want string
	}{
		{driver.MetricDataRequest{ScanBy: "Up", TokenErr: errors.New("bad token")}, "'scanBy'"},
		{driver.MetricDataRequest{TokenErr: errors.New("bad token"), Queries: []driver.MetricDataQuery{{ID: "a", MetricStat: &bad}}}, "bad token"},
		{driver.MetricDataRequest{Queries: []driver.MetricDataQuery{{ID: "a", MetricStat: &bad}}}, "MetricDataQueries.member.1.MetricStat.Period"},
	} {
		_, err := newTestMock().QueryMetricData(context.Background(), &tc.req)
		requireRefusal(t, err, tc.want)
	}
}

func TestListRecentMetrics(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))

	for _, name := range []string{"Older", "Fresh"} {
		clock.Advance(24 * time.Hour)
		requireNoError(t, m.PutMetricData(context.Background(), []driver.MetricDatum{
			{Namespace: "N", MetricName: name, Value: 1, Timestamp: clock.Now()},
		}))
	}

	for recent, want := range map[string]int{"": 2, "PT3H": 1} {
		got, err := m.ListRecentMetrics(context.Background(), recent)
		requireNoError(t, err)
		assertEqual(t, want, len(got))
	}

	_, err := m.ListRecentMetrics(context.Background(), "PT4H")
	requireRefusal(t, err, "[PT3H]")
}

func TestAnomalyDetectorPageSize(t *testing.T) {
	for n, ok := range map[int]bool{0: false, 1: true, 100: true, 101: false} {
		_, err := newTestMock().DescribeAnomalyDetectors(context.Background(), &driver.AnomalyDetectorFilter{MaxResults: &n})
		assertError(t, err, !ok)
	}
}

func TestMetricWidgetImage(t *testing.T) {
	m := newTestMock()

	png, err := m.MetricWidgetImage(context.Background(), &driver.MetricWidgetRequest{Widget: `{"metrics":[["N","M"]]}`})
	requireNoError(t, err)
	assertEqual(t, "\x89PNG", string(png[:4]))

	for _, tc := range []struct {
		req  driver.MetricWidgetRequest
		want string
	}{
		{driver.MetricWidgetRequest{Format: "gif"}, "MetricWidget is required"},
		{driver.MetricWidgetRequest{Widget: "{", Format: "image/png"}, "Invalid OutputFormat"},
		{driver.MetricWidgetRequest{Widget: `{"metrics":[["N","M"]],"width":0}`}, "The width 0 is not valid"},
	} {
		_, err := m.MetricWidgetImage(context.Background(), &tc.req)
		requireRefusal(t, err, tc.want)
	}
}
