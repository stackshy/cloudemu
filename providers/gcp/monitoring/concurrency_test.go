package monitoring

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestConcurrentAlarmState evaluates one alarm from several goroutines while
// others read it. A stored alarm is never written in place, so the race detector
// must stay quiet and each state change is recorded.
func TestConcurrentAlarmState(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	err := m.CreateAlarm(ctx, driver.AlarmConfig{
		Name: "race", Namespace: "app", MetricName: "cpu", ComparisonOperator: "GreaterThanThreshold",
		Threshold: 50, Period: 60, EvaluationPeriods: 1, Stat: "Average",
	})
	if err != nil {
		t.Fatalf("create alarm: %v", err)
	}

	now := m.opts.Clock.Now()

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				state := []string{"ALARM", "OK"}[i%2]
				if err := m.SetAlarmState(ctx, "race", state, fmt.Sprintf("%d-%d", w, i)); err != nil {
					t.Errorf("write: %v", err)
					return
				}

				if err := m.PutMetricData(ctx, []driver.MetricDatum{{Namespace: "app", MetricName: "cpu", Value: float64(100 * (i % 2)), Timestamp: now}}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.DescribeAlarms(ctx, []string{"race"})
				_, _ = m.GetAlarmHistory(ctx, "race", 0)
			}
		}()
	}

	wg.Wait()

	alarms, err := m.DescribeAlarms(ctx, []string{"race"})
	if err != nil || len(alarms) != 1 {
		t.Fatalf("alarms = %v, %v, want one", alarms, err)
	}

	history, err := m.GetAlarmHistory(ctx, "race", 0)
	if err != nil || len(history) == 0 {
		t.Fatalf("history = %v, %v, want the state changes", history, err)
	}
}
