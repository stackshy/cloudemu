package cloudwatch_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscw "github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/stackshy/cloudemu/v2/config"
)

// TestSDKRetention puts ten minutes of data and reads it with GetMetricData at
// each age CloudWatch keeps it at: a period shorter than the retained one is
// empty, and the retained one returns the roll-up.
func TestSDKRetention(t *testing.T) {
	const day = 24 * time.Hour

	fc := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	client, ctx := newCWClientClock(t, fc)
	start := fc.Now()

	for minute := range 10 {
		if _, err := client.PutMetricData(ctx, &awscw.PutMetricDataInput{
			Namespace: aws.String("App"),
			MetricData: []cwtypes.MetricDatum{{
				MetricName: aws.String("Latency"), Value: aws.Float64(float64(minute)), Timestamp: aws.Time(start.Add(time.Duration(minute) * time.Minute)),
			}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	read := func(period int32, stat string) []float64 {
		t.Helper()

		out, err := client.GetMetricData(ctx, &awscw.GetMetricDataInput{
			StartTime: aws.Time(start), EndTime: aws.Time(start.Add(time.Hour)), ScanBy: cwtypes.ScanByTimestampAscending,
			MetricDataQueries: []cwtypes.MetricDataQuery{{Id: aws.String("m"), MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{Namespace: aws.String("App"), MetricName: aws.String("Latency")},
				Period: aws.Int32(period), Stat: aws.String(stat),
			}}},
		})
		if err != nil {
			t.Fatal(err)
		}

		return out.MetricDataResults[0].Values
	}

	for _, step := range []struct {
		age    time.Duration
		period int32
		stat   string
		want   []float64
	}{
		{14 * day, 60, "Sum", []float64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}},
		{16 * day, 60, "Sum", nil},
		{16 * day, 300, "Sum", []float64{10, 35}},
		{16 * day, 300, "Maximum", []float64{4, 9}},
		{16 * day, 300, "p50", []float64{2, 7}},
		{64 * day, 300, "Sum", nil},
		{64 * day, 3600, "Average", []float64{4.5}},
		{456 * day, 86400, "Sum", nil},
	} {
		fc.Set(start.Add(step.age))

		if got := read(step.period, step.stat); fmt.Sprint(got) != fmt.Sprint(step.want) {
			t.Errorf("after %v, %s over %ds = %v, want %v", step.age, step.stat, step.period, got, step.want)
		}
	}

	list, err := client.ListMetrics(ctx, &awscw.ListMetricsInput{Namespace: aws.String("App")})
	if err != nil || len(list.Metrics) != 0 {
		t.Errorf("ListMetrics after the retention = %+v %v, want no metric", list, err)
	}
}

// TestSDKPutMetricDataQuota checks the entry quota of one call. A refused call
// stores nothing.
func TestSDKPutMetricDataQuota(t *testing.T) {
	client, ctx := newCWClient(t)

	put := func(entries int) error {
		data := make([]cwtypes.MetricDatum, entries)
		for i := range data {
			data[i] = cwtypes.MetricDatum{MetricName: aws.String("M"), Value: aws.Float64(1)}
		}

		_, err := client.PutMetricData(ctx, &awscw.PutMetricDataInput{Namespace: aws.String("App"), MetricData: data})

		return err
	}

	var refused *cwtypes.InvalidParameterValueException
	if err := put(1_001); !errors.As(err, &refused) {
		t.Fatalf("1001 entries: %v, want InvalidParameterValueException", err)
	}

	if want := "The collection MetricData must not have a size greater than 1000."; refused.ErrorMessage() != want {
		t.Errorf("message = %q, want %q", refused.ErrorMessage(), want)
	}

	if list, err := client.ListMetrics(ctx, &awscw.ListMetricsInput{}); err != nil || len(list.Metrics) != 0 {
		t.Errorf("a refused call stored %+v %v", list, err)
	}

	if err := put(1_000); err != nil {
		t.Errorf("1000 entries: %v", err)
	}
}
