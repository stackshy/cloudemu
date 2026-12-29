package cloudwatch

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func TestMetricStatisticsRules(t *testing.T) {
	m := newTestMock()

	refused := func(name, reason, message string, in driver.MetricStatisticsInput) drivertest.Refusal {
		return drivertest.Refusal{Name: name, Reason: reason, Message: message, Call: func() error {
			_, err := m.GetMetricStatistics(context.Background(), &in)

			return err
		}}
	}
	one, many := []string{"Sum"}, make([]string, 11)

	drivertest.RunRefusals(t, []drivertest.Refusal{
		refused("both", "InvalidParameterCombination", "Must specify either Statistics or ExtendedStatistics, but not both.",
			driver.MetricStatisticsInput{Period: 60, Statistics: one, ExtendedStatistics: []string{"p99"}}),
		refused("none", "MissingParameter", "Must specify either Statistics or ExtendedStatistics.", driver.MetricStatisticsInput{Period: 60}),
		refused("too many", "InvalidParameterValue", "The collection ExtendedStatistics must not have more than 10 members.",
			driver.MetricStatisticsInput{Period: 60, ExtendedStatistics: many}),
		refused("not a percentile", "InvalidParameterValue",
			"The value tm90 for parameter ExtendedStatistics is not supported. Specify a percentile between p0.0 and p100.",
			driver.MetricStatisticsInput{Period: 60, ExtendedStatistics: []string{"tm90"}}),
	})

	if _, err := m.GetMetricStatistics(context.Background(), &driver.MetricStatisticsInput{Statistics: one}); err == nil {
		t.Error("a request without Period passed")
	}
}

// TestMetricStatisticsPerUnit reads one datapoint for each unit, with all the
// statistics the request asks for.
func TestMetricStatisticsPerUnit(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	at := m.opts.Clock.Now().Add(-10 * time.Minute).Truncate(time.Minute)

	requireNoError(t, m.PutMetricData(ctx, []driver.MetricDatum{
		{Namespace: "NS", MetricName: "M", Value: 3, Unit: "Bytes", Timestamp: at},
		{Namespace: "NS", MetricName: "M", Value: 5, Unit: "Percent", Timestamp: at},
	}))

	got, err := m.GetMetricStatistics(ctx, &driver.MetricStatisticsInput{
		Namespace: "NS", MetricName: "M", Period: 60, StartTime: at, EndTime: at.Add(time.Minute), Statistics: []string{"Sum", "SampleCount"},
	})
	requireNoError(t, err)

	if len(got) != 2 || got[0].Unit != "Bytes" || got[1].Unit != "Percent" {
		t.Fatalf("datapoints = %+v, want one for Bytes and one for Percent", got)
	}

	if got[0].Sum == nil || *got[0].Sum != 3 || got[0].SampleCount == nil || got[0].Average != nil {
		t.Errorf("Bytes datapoint = %+v", got[0])
	}
}
