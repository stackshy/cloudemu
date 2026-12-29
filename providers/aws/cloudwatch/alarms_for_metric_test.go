package cloudwatch

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func TestDescribeAlarmsForMetric(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	host := map[string]string{"host": "a"}

	for name, dims := range map[string]map[string]string{"b": host, "a": host, "other": {"host": "b"}, "none": nil} {
		requireNoError(t, m.CreateAlarm(ctx, driver.AlarmConfig{
			Name: name, Namespace: "App", MetricName: "Errors", Dimensions: dims, Stat: "Sum", Period: 60,
			EvaluationPeriods: 1, Threshold: 1, ComparisonOperator: "GreaterThanThreshold",
		}))
	}

	for want, f := range map[string]driver.AlarmMetricFilter{
		"ab":   {Dimensions: host},
		"none": {},
		"":     {Dimensions: host, Period: 300},
	} {
		f.Namespace, f.MetricName = "App", "Errors"

		alarms, err := m.DescribeAlarmsForMetric(ctx, &f)
		requireNoError(t, err)

		got := ""
		for i := range alarms {
			got += alarms[i].Name
		}

		assertEqual(t, want, got)
	}
}

func TestLookupRefusals(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	alarms := func(f driver.AlarmMetricFilter) func() error {
		return func() error {
			_, err := m.DescribeAlarmsForMetric(ctx, &f)

			return err
		}
	}
	detectors := func(types ...string) func() error {
		return func() error {
			_, err := m.DescribeAnomalyDetectors(ctx, &driver.AnomalyDetectorFilter{Types: types})

			return err
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "namespace", Reason: "MissingParameter", Message: "The parameter Namespace is required.",
			Call: alarms(driver.AlarmMetricFilter{MetricName: "Errors"})},
		{Name: "metric", Reason: "MissingParameter", Message: "The parameter MetricName is required.",
			Call: alarms(driver.AlarmMetricFilter{Namespace: "App"})},
		{Name: "types", Reason: "InvalidParameterValue", Message: "AnomalyDetectorTypes can have at most 2 members.",
			Call: detectors("METRIC_MATH", "SINGLE_METRIC", "SINGLE_METRIC")},
		{Name: "type", Reason: "InvalidParameterValue",
			Message: "The value X for parameter AnomalyDetectorTypes is not valid. Valid values are SINGLE_METRIC and METRIC_MATH.",
			Call:    detectors("X")},
	})
}

func TestDescribeAnomalyDetectorsFilter(t *testing.T) {
	m, ctx := newTestMock(), context.Background()

	for _, d := range []driver.AnomalyDetector{
		{Namespace: "App", MetricName: "Errors", Stat: "Sum", Dimensions: map[string]string{"host": "a", "zone": "b"}},
		{Namespace: "App", MetricName: "Calls", Stat: "Sum"},
	} {
		requireNoError(t, m.PutAnomalyDetector(ctx, d))
	}

	for _, tc := range []struct {
		filter driver.AnomalyDetectorFilter
		want   int
	}{
		{driver.AnomalyDetectorFilter{}, 2},
		{driver.AnomalyDetectorFilter{Types: []string{driver.DetectorTypeMetricMath}}, 0},
		{driver.AnomalyDetectorFilter{MetricName: "Calls"}, 1},
		{driver.AnomalyDetectorFilter{Dimensions: map[string]string{"host": "a"}}, 1},
		{driver.AnomalyDetectorFilter{Dimensions: map[string]string{"host": "b"}}, 0},
	} {
		got, err := m.DescribeAnomalyDetectors(ctx, &tc.filter)
		requireNoError(t, err)
		assertEqual(t, tc.want, len(got))
	}
}
