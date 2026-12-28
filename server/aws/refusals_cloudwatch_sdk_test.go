package aws_test

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
)

// alarmRefusal puts an alarm that is valid until change breaks it.
func alarmRefusal(name string, change func(in *cloudwatch.PutMetricAlarmInput)) refusal {
	in := &cloudwatch.PutMetricAlarmInput{
		AlarmName: aws.String("a"), MetricName: aws.String("m"), Namespace: aws.String("n"), Period: aws.Int32(60),
		EvaluationPeriods: aws.Int32(1), Threshold: aws.Float64(1), Statistic: cwtypes.StatisticAverage,
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold,
	}
	change(in)

	return refusal{"alarm " + name, func(ctx context.Context, cfg aws.Config) error {
		_, err := cloudwatch.NewFromConfig(cfg).PutMetricAlarm(ctx, in)

		return err
	}}
}

// mathRefusal puts a metric math alarm on queries.
func mathRefusal(name string, queries []cwtypes.MetricDataQuery, change ...func(in *cloudwatch.PutMetricAlarmInput)) refusal {
	return alarmRefusal("math "+name, func(in *cloudwatch.PutMetricAlarmInput) {
		in.MetricName, in.Namespace, in.Period, in.Statistic, in.Metrics = nil, nil, nil, "", queries

		for _, c := range change {
			c(in)
		}
	})
}

func statQuery(id string, period int32, stat string) cwtypes.MetricDataQuery {
	return cwtypes.MetricDataQuery{Id: aws.String(id), MetricStat: &cwtypes.MetricStat{
		Metric: &cwtypes.Metric{Namespace: aws.String("n"), MetricName: aws.String("m")}, Period: aws.Int32(period), Stat: aws.String(stat),
	}}
}

func exprQuery(id, expression string) cwtypes.MetricDataQuery {
	return cwtypes.MetricDataQuery{Id: aws.String(id), Expression: aws.String(expression), ReturnData: aws.Bool(false)}
}

func manyQueries(n int, query func(id string) cwtypes.MetricDataQuery) []cwtypes.MetricDataQuery {
	out := make([]cwtypes.MetricDataQuery, 0, n)
	for i := range n {
		out = append(out, query("q"+strconv.Itoa(i)))
	}

	return out
}

// windowRefusal puts an alarm with an EvaluationWindow, which this SDK version
// does not know, in the query protocol.
func windowRefusal(name, period, key, value string) refusal {
	return rawRefusal("alarm "+name, "monitoring", url.Values{
		"Action": {"PutMetricAlarm"}, "Version": {"2010-08-01"}, "AlarmName": {"a"}, "Namespace": {"n"}, "MetricName": {"m"},
		"Period": {period}, "EvaluationPeriods": {"1"}, "Threshold": {"1"}, "Statistic": {"Average"},
		"ComparisonOperator": {"GreaterThanThreshold"}, "EvaluationWindow." + key: {value},
	})
}

func alarmRefusals() []refusal {
	type input = cloudwatch.PutMetricAlarmInput

	m1 := statQuery("m1", 60, "Sum")
	hidden := m1
	hidden.ReturnData = aws.Bool(false)
	badPeriod := exprQuery("e1", "m1 * 2")
	badPeriod.Period = aws.Int32(7)

	band := func(in *input) {
		in.Threshold, in.ThresholdMetricId = nil, aws.String("e1")
		in.ComparisonOperator = cwtypes.ComparisonOperatorGreaterThanUpperThreshold
	}
	bandQueries := []cwtypes.MetricDataQuery{m1, exprQuery("e1", "ANOMALY_DETECTION_BAND(m1, 2)")}

	return []refusal{
		alarmRefusal("name", func(in *input) { in.AlarmName = nil }),
		alarmRefusal("operator", func(in *input) { in.ComparisonOperator = "Above" }),
		alarmRefusal("unit", func(in *input) { in.Unit = "Miles" }),
		alarmRefusal("both statistics", func(in *input) { in.ExtendedStatistic = aws.String("p90") }),
		alarmRefusal("no statistic", func(in *input) { in.Statistic = "" }),
		alarmRefusal("statistic", func(in *input) { in.Statistic = "Median" }),
		alarmRefusal("extended statistic", func(in *input) { in.Statistic, in.ExtendedStatistic = "", aws.String("p900") }),
		alarmRefusal("datapoints", func(in *input) { in.DatapointsToAlarm = aws.Int32(2) }),
		alarmRefusal("period", func(in *input) { in.Period = aws.Int32(45) }),
		alarmRefusal("more than a day", func(in *input) { in.EvaluationPeriods = aws.Int32(1441) }),
		alarmRefusal("more than a week", func(in *input) { in.Period, in.EvaluationPeriods = aws.Int32(3600), aws.Int32(169) }),
		alarmRefusal("low sample", func(in *input) { in.EvaluateLowSampleCountPercentile = aws.String("skip") }),
		windowRefusal("wall clock period", "120", "WallClockWindow.Timezone", "UTC"),
		windowRefusal("time zone", "60", "WallClockWindow.Timezone", "Mars"),
		windowRefusal("empty window", "60", "Other", ""),
		alarmRefusal("band without id", func(in *input) { in.ComparisonOperator = cwtypes.ComparisonOperatorGreaterThanUpperThreshold }),
		alarmRefusal("threshold id without metrics", func(in *input) { in.ThresholdMetricId = aws.String("e1") }),
		alarmRefusal("no metric", func(in *input) { in.MetricName = nil }),
		mathRefusal("with metric name", []cwtypes.MetricDataQuery{m1}, func(in *input) { in.MetricName = aws.String("m") }),
		mathRefusal("too many metrics", manyQueries(11, func(id string) cwtypes.MetricDataQuery { return statQuery(id, 60, "Sum") })),
		mathRefusal("too many expressions", manyQueries(11, func(id string) cwtypes.MetricDataQuery { return exprQuery(id, "1") })),
		mathRefusal("id", []cwtypes.MetricDataQuery{statQuery("M1", 60, "Sum")}),
		mathRefusal("id twice", []cwtypes.MetricDataQuery{m1, m1}),
		mathRefusal("empty entry", []cwtypes.MetricDataQuery{{Id: aws.String("m1")}}),
		mathRefusal("entry period", []cwtypes.MetricDataQuery{statQuery("m1", 45, "Sum")}),
		mathRefusal("entry statistic", []cwtypes.MetricDataQuery{statQuery("m1", 60, "")}),
		mathRefusal("expression period", []cwtypes.MetricDataQuery{m1, badPeriod}),
		mathRefusal("no data returned", []cwtypes.MetricDataQuery{hidden}),
		mathRefusal("threshold id", []cwtypes.MetricDataQuery{m1}, band),
		mathRefusal("reference", []cwtypes.MetricDataQuery{m1, exprQuery("e1", "m2 * 2")}),
		mathRefusal("cycle", []cwtypes.MetricDataQuery{m1, exprQuery("e1", "e2 * 2"), exprQuery("e2", "e1 * 2")}),
		mathRefusal("type", []cwtypes.MetricDataQuery{m1, exprQuery("e1", "SUM(METRICS(), 1, 2)")}),
		mathRefusal("operator without band", []cwtypes.MetricDataQuery{m1, exprQuery("e1", "m1 * 2")}, band,
			func(in *input) { in.ComparisonOperator = cwtypes.ComparisonOperatorGreaterThanThreshold }),
		mathRefusal("band and threshold", bandQueries, band, func(in *input) { in.Threshold = aws.Float64(0) }),
		mathRefusal("no band", []cwtypes.MetricDataQuery{m1, exprQuery("e1", "m1 * 2")}, band),
	}
}

func alarmStateRefusals() []refusal {
	state := func(name string, value cwtypes.StateValue, reason, data *string) refusal {
		return refusal{"alarm state " + name, func(ctx context.Context, cfg aws.Config) error {
			_, err := cloudwatch.NewFromConfig(cfg).SetAlarmState(ctx, &cloudwatch.SetAlarmStateInput{
				AlarmName: aws.String("none"), StateValue: value, StateReason: reason, StateReasonData: data,
			})

			return err
		}}
	}
	why := aws.String("why")

	return []refusal{
		state("no reason", "OK", nil, nil),
		state("value", "FINE", why, nil),
		state("reason length", "OK", aws.String(strings.Repeat("r", 1024)), nil),
		state("data length", "OK", why, aws.String(strings.Repeat("1", 4001))),
		state("data", "OK", why, aws.String("{")),
		state("alarm", "OK", why, nil),
	}
}

func detectorRefusals() []refusal {
	type input = cloudwatch.PutAnomalyDetectorInput

	single := func(stat string, dims int) *cwtypes.SingleMetricAnomalyDetector {
		d := &cwtypes.SingleMetricAnomalyDetector{Namespace: aws.String("n"), MetricName: aws.String("m"), Stat: aws.String(stat)}
		for i := range dims {
			d.Dimensions = append(d.Dimensions, cwtypes.Dimension{Name: aws.String("d" + strconv.Itoa(i)), Value: aws.String("v")})
		}

		return d
	}
	put := func(name string, in *input) refusal {
		return refusal{"detector " + name, func(ctx context.Context, cfg aws.Config) error {
			_, err := cloudwatch.NewFromConfig(cfg).PutAnomalyDetector(ctx, in)

			return err
		}}
	}
	math := func(name string, queries ...cwtypes.MetricDataQuery) refusal {
		return put("math "+name, &input{MetricMathAnomalyDetector: &cwtypes.MetricMathAnomalyDetector{MetricDataQueries: queries}})
	}
	config := func(name string, c *cwtypes.AnomalyDetectorConfiguration) refusal {
		return put(name, &input{SingleMetricAnomalyDetector: single("Sum", 0), Configuration: c})
	}
	now := time.Unix(1700000000, 0)
	m1 := statQuery("m1", 60, "Sum")

	return []refusal{
		put("empty", &input{}),
		put("two forms", &input{SingleMetricAnomalyDetector: single("Sum", 0), Namespace: aws.String("n")}),
		put("namespace", &input{SingleMetricAnomalyDetector: &cwtypes.SingleMetricAnomalyDetector{}}),
		put("statistic", &input{SingleMetricAnomalyDetector: single("Median", 0)}),
		put("dimensions", &input{SingleMetricAnomalyDetector: single("Sum", 31)}),
		math("empty"),
		math("id", statQuery("M1", 60, "Sum")),
		math("two series", m1, statQuery("m2", 60, "Sum")),
		math("band", m1, exprQuery("e1", "ANOMALY_DETECTION_BAND(m1, 2)")),
		math("reference", m1, exprQuery("e1", "m2 * 2")),
		math("cycle", m1, exprQuery("e1", "e2 * 2"), exprQuery("e2", "e1 * 2")),
		math("type", m1, exprQuery("e1", "SUM(METRICS(), 1, 2)")),
		config("excluded ranges", &cwtypes.AnomalyDetectorConfiguration{ExcludedTimeRanges: make([]cwtypes.Range, 11)}),
		config("time zone", &cwtypes.AnomalyDetectorConfiguration{MetricTimezone: aws.String(strings.Repeat("z", 51))}),
		config("range without end", &cwtypes.AnomalyDetectorConfiguration{ExcludedTimeRanges: []cwtypes.Range{{StartTime: &now}}}),
		config("range backwards", &cwtypes.AnomalyDetectorConfiguration{ExcludedTimeRanges: []cwtypes.Range{{StartTime: &now, EndTime: &now}}}),
		{"alarms for no namespace", func(ctx context.Context, cfg aws.Config) error {
			_, err := cloudwatch.NewFromConfig(cfg).DescribeAlarmsForMetric(ctx,
				&cloudwatch.DescribeAlarmsForMetricInput{MetricName: aws.String("m")})

			return err
		}},
		{"alarms for no metric", func(ctx context.Context, cfg aws.Config) error {
			_, err := cloudwatch.NewFromConfig(cfg).DescribeAlarmsForMetric(ctx,
				&cloudwatch.DescribeAlarmsForMetricInput{Namespace: aws.String("n")})

			return err
		}},
		{"detector type", func(ctx context.Context, cfg aws.Config) error {
			_, err := cloudwatch.NewFromConfig(cfg).DescribeAnomalyDetectors(ctx,
				&cloudwatch.DescribeAnomalyDetectorsInput{AnomalyDetectorTypes: []cwtypes.AnomalyDetectorType{"X"}})

			return err
		}},
		{"detector types", func(ctx context.Context, cfg aws.Config) error {
			_, err := cloudwatch.NewFromConfig(cfg).DescribeAnomalyDetectors(ctx,
				&cloudwatch.DescribeAnomalyDetectorsInput{AnomalyDetectorTypes: []cwtypes.AnomalyDetectorType{"X", "X", "X"}})

			return err
		}},
		{"detector delete", func(ctx context.Context, cfg aws.Config) error {
			_, err := cloudwatch.NewFromConfig(cfg).DeleteAnomalyDetector(ctx,
				&cloudwatch.DeleteAnomalyDetectorInput{SingleMetricAnomalyDetector: single("Sum", 0)})

			return err
		}},
		{"detector delete statistic", func(ctx context.Context, cfg aws.Config) error {
			_, err := cloudwatch.NewFromConfig(cfg).DeleteAnomalyDetector(ctx,
				&cloudwatch.DeleteAnomalyDetectorInput{SingleMetricAnomalyDetector: single("Median", 0)})

			return err
		}},
	}
}

func metricDataRefusals() []refusal {
	put := func(name string, unit cwtypes.StandardUnit) refusal {
		return refusal{"metric data " + name, func(ctx context.Context, cfg aws.Config) error {
			_, err := cloudwatch.NewFromConfig(cfg).PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
				Namespace: aws.String("n"), MetricData: []cwtypes.MetricDatum{
					{MetricName: aws.String("m"), Value: aws.Float64(1)},
					{MetricName: aws.String("m"), Value: aws.Float64(1), Unit: unit},
				},
			})

			return err
		}}
	}
	dashboard := func(name, body string) refusal {
		return refusal{"dashboard " + name, func(ctx context.Context, cfg aws.Config) error {
			_, err := cloudwatch.NewFromConfig(cfg).PutDashboard(ctx,
				&cloudwatch.PutDashboardInput{DashboardName: aws.String("d"), DashboardBody: aws.String(body)})

			return err
		}}
	}

	return []refusal{put("unit", "Miles"), dashboard("json", "{"), dashboard("array", "[]"), dashboard("null", "null")}
}

func TestCloudWatchRefusals(t *testing.T) {
	var rows []refusal

	for _, group := range [][]refusal{alarmRefusals(), alarmStateRefusals(), detectorRefusals(), metricDataRefusals()} {
		rows = append(rows, group...)
	}

	checkRefusals(t, "cloudwatch", rows)
}
