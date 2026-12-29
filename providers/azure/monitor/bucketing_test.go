package monitor

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// TestGetMetricDataWideWindowIsFast queries a 100-year window at a one-minute
// period. Bucketing used to step through every period of the window (about 50
// million), which took minutes under -race.
func TestGetMetricDataWideWindowIsFast(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 30, 0, time.UTC)
	m := New(config.NewOptions(config.WithClock(config.NewFakeClock(now))))

	data := []driver.MetricDatum{
		{Namespace: "ns", MetricName: "m", Value: 1, Timestamp: now},
		{Namespace: "ns", MetricName: "m", Value: 3, Timestamp: now.Add(10 * time.Second)},
		{Namespace: "ns", MetricName: "m", Value: 10, Timestamp: now.Add(2 * time.Minute)},
	}
	if err := m.PutMetricData(ctx, data); err != nil {
		t.Fatal(err)
	}

	start := time.Unix(0, 0).UTC()
	began := time.Now()

	res, err := m.GetMetricData(ctx, driver.GetMetricInput{
		Namespace: "ns", MetricName: "m", StartTime: start, EndTime: now.AddDate(50, 0, 0), Period: 60, Stat: "Average",
	})
	if err != nil {
		t.Fatal(err)
	}

	if elapsed := time.Since(began); elapsed > 5*time.Second {
		t.Fatalf("GetMetricData took %v", elapsed)
	}

	if len(res.Timestamps) != 2 || res.Values[0] != 2 || res.Values[1] != 10 {
		t.Fatalf("buckets = %v %v, want [2 10]", res.Timestamps, res.Values)
	}

	if want := now.Truncate(time.Minute); !res.Timestamps[0].Equal(want) {
		t.Fatalf("first bucket = %v, want %v", res.Timestamps[0], want)
	}
}
