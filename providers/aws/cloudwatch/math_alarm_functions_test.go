package cloudwatch

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func exprAlarm(name, expr string) driver.AlarmConfig {
	cfg := rateAlarm(name)
	cfg.Metrics[2].Expression = expr

	return cfg
}

// IF is a metric-math function now: 30 errors make the condition true, so the
// alarm on IF(err>5,1,0) > 20 would not fire, but > 0 does.
func TestMathAlarmIfExpression(t *testing.T) {
	m, fc, _ := newClockMock()
	ctx := context.Background()

	putMath(t, m, fc, "Errors", 30)
	fc.Advance(time.Second)

	cfg := exprAlarm("busy", "IF(err > 5, 1, 0)")
	cfg.Threshold = 0
	requireNoError(t, m.CreateAlarm(ctx, cfg))
	assertEqual(t, stateAlarm, stateOf(t, m, "busy"))

	quiet := exprAlarm("quiet", "IF(err > 50, 1, 0)")
	quiet.Threshold = 0
	requireNoError(t, m.CreateAlarm(ctx, quiet))
	assertEqual(t, stateOK, stateOf(t, m, "quiet"))
}

func TestMathAlarmFillExpression(t *testing.T) {
	m, fc, _ := newClockMock()
	ctx := context.Background()

	putMath(t, m, fc, "Errors", 30)
	fc.Advance(time.Second)

	cfg := exprAlarm("filled", "FILL(err, 0)")
	requireNoError(t, m.CreateAlarm(ctx, cfg))
	assertEqual(t, stateAlarm, stateOf(t, m, "filled"))
}

func TestMathAlarmRejectsSearchAndArrays(t *testing.T) {
	tests := []struct {
		name string
		expr string
		ok   bool
	}{
		{"search", `SEARCH('{M/App} MetricName="Errors"', 'Sum')`, false},
		{"bare METRICS array", "METRICS()", false},
		{"filled array", "FILL(METRICS(), 0)", false},
		{"array literal", "[err, req]", false},
		{"sum of METRICS is one series", "SUM(METRICS())", true},
		{"scalar result", "AVG(err)", false},
		{"unknown function", "NOSUCH(err)", false},
		{"unbalanced paren", "(err + req", false},
		{"unknown reference", "err + nothere", false},
		{"IF", "IF(err > 1, err, req)", true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, _, _ := newClockMock()
			err := m.CreateAlarm(context.Background(), exprAlarm("a", tc.expr))

			if tc.ok {
				requireNoError(t, err)
				return
			}

			assertError(t, err, true)
		})
	}
}

func TestMathAlarmSearchInHelperRejected(t *testing.T) {
	m, _, _ := newClockMock()
	cfg := rateAlarm("a")
	cfg.Metrics = append(cfg.Metrics, driver.MetricDataQuery{
		ID: "found", Expression: `SEARCH('{M/App}', 'Sum')`, ReturnData: boolRef(false),
	})

	err := m.CreateAlarm(context.Background(), cfg)
	assertError(t, err, true)

	if !strings.Contains(err.Error(), "found") {
		t.Fatalf("error should name the expression: %v", err)
	}
}

func TestDetectorRejectsSearchAndMetrics(t *testing.T) {
	m, _, _ := newClockMock()
	base := func(expr string) driver.AnomalyDetector {
		return driver.AnomalyDetector{Metrics: []driver.MetricDataQuery{
			{ID: "err", ReturnData: boolRef(false), MetricStat: &driver.MetricStat{Namespace: mathNS, MetricName: "Errors", Period: 60, Stat: "Sum"}},
			{ID: "e1", Expression: expr, ReturnData: boolRef(true)},
		}}
	}

	assertError(t, m.PutAnomalyDetector(context.Background(), base(`SEARCH('{M/App}', 'Sum')`)), true)
	assertError(t, m.PutAnomalyDetector(context.Background(), base("SUM(METRICS())")), true)
	assertError(t, m.PutAnomalyDetector(context.Background(), base("err * 2")), false)
}
