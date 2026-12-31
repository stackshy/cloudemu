package cloudwatch

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const testDay = 24 * time.Hour

// readSums returns the Sum of every period of the lazy metric from from to now.
func readSums(t *testing.T, m *Mock, fc *config.FakeClock, from time.Time, period int) []float64 {
	t.Helper()

	out, err := m.GetMetricData(context.Background(), driver.GetMetricInput{
		Namespace: lazyNS, MetricName: lazyMetric, StartTime: from, EndTime: fc.Now().Add(time.Second), Period: period, Stat: "Sum",
	})
	requireNoError(t, err)

	return out.Values
}

// Data gets coarser with age and is gone after 455 days, as on CloudWatch.
func TestRetentionSchedule(t *testing.T) {
	m, fc, _ := newClockMock()
	start := fc.Now()

	for range 3 {
		putValue(t, m, fc, lazyNS, 2)
		fc.Advance(20 * time.Second)
	}

	for _, step := range []struct {
		age  time.Duration
		want map[int]int // datapoints by period
	}{
		{time.Hour, map[int]int{20: 3, 60: 1}},
		{4 * time.Hour, map[int]int{20: 0, 60: 1}},
		{16 * testDay, map[int]int{60: 0, 300: 1}},
		{64 * testDay, map[int]int{300: 0, 3600: 1}},
		{456 * testDay, map[int]int{3600: 0, 86400: 0}},
	} {
		fc.Set(start.Add(step.age))

		for period, want := range step.want {
			got := readSums(t, m, fc, start, period)
			if len(got) != want || (want == 1 && got[0] != 6) {
				t.Errorf("after %v, period %d: %v, want %d datapoints of the sum 6", step.age, period, got, want)
			}
		}
	}

	ids, err := m.ListMetricsDetailed(context.Background())
	requireNoError(t, err)
	assertEqual(t, 0, len(ids))
}

// A query that starts inside a rolled-up bucket reads the whole bucket:
// GetMetricStatistics rounds its start down to the resolution of the data.
func TestRetentionRoundsTheStartDown(t *testing.T) {
	m, fc, _ := newClockMock()
	start := fc.Now()
	putValue(t, m, fc, lazyNS, 4)
	fc.Advance(20 * testDay)

	if got := readSums(t, m, fc, start.Add(2*time.Minute), 300); len(got) != 1 || got[0] != 4 {
		t.Fatalf("query from the middle of the bucket = %v, want 4", got)
	}

	if units := m.MetricUnits(context.Background(), &driver.GetMetricInput{
		Namespace: lazyNS, MetricName: lazyMetric, StartTime: start.Add(2 * time.Minute), EndTime: fc.Now(), Period: 300,
	}); !slices.Equal(units, []string{"None"}) {
		t.Fatalf("units from the middle of the bucket = %v", units)
	}
}

// A tick drops the data of a series nobody reads or writes, and says so.
func TestRetentionOnTick(t *testing.T) {
	m, fc, _ := newClockMock()
	putValue(t, m, fc, lazyNS, 1)

	if m.Tick(context.Background(), fc.Now()) {
		t.Error("a tick without due work reports a change")
	}

	fc.Advance(456 * testDay)

	if !m.Tick(context.Background(), fc.Now()) {
		t.Error("a tick that dropped data reports no change")
	}
}

// 50,000 datapoints of one minute, as the emulator's own request metrics are
// put, take no more state than one datapoint of statistics.
func TestRetentionBoundsTheSnapshot(t *testing.T) {
	m, fc, _ := newClockMock()
	auto := m.AutoMetrics()

	const maxState = 2 << 10

	for range 50_000 {
		requireNoError(t, auto.PutMetricData(context.Background(), []driver.MetricDatum{
			{Namespace: lazyNS, MetricName: lazyMetric, Value: 1, Unit: "Count", Timestamp: fc.Now()},
		}))
	}

	seg, err := snapshottest.Take(context.Background(), m, snapshot.Options{})
	requireNoError(t, err)

	if len(seg.State) > maxState {
		t.Fatalf("snapshot after 50,000 puts = %d bytes, want at most %d", len(seg.State), maxState)
	}

	if got := readSums(t, m, fc, fc.Now(), 60); len(got) != 1 || got[0] != 50_000 {
		t.Fatalf("sum = %v, want 50000", got)
	}
}

// PutMetricData refuses an oversized call as a whole. The emulator's own
// metrics are no API call and have no quota.
func TestQuotaPutMetricData(t *testing.T) {
	data := func(n int) []driver.MetricDatum {
		out := make([]driver.MetricDatum, n)
		for i := range out {
			out[i] = driver.MetricDatum{Namespace: lazyNS, MetricName: lazyMetric, Value: 1}
		}

		return out
	}

	wide := data(1)
	wide[0].Dimensions = map[string]string{}

	for i := range 31 {
		wide[0].Dimensions[fmt.Sprint(i)] = "v"
	}

	m, fc, _ := newClockMock()
	ctx := context.Background()

	for name, call := range map[string][]driver.MetricDatum{"1001 entries": data(1_001), "31 dimensions": wide} {
		if err := m.PutMetricData(ctx, call); !errors.IsInvalidArgument(err) {
			t.Errorf("%s: %v, want InvalidArgument", name, err)
		}
	}

	if ids, _ := m.ListMetricsDetailed(ctx); len(ids) != 0 {
		t.Fatalf("a refused call stored %+v", ids)
	}

	requireNoError(t, m.PutMetricData(ctx, data(1_000)))
	requireNoError(t, m.AutoMetrics().PutMetricData(ctx, data(1_001)))

	if got := readSums(t, m, fc, fc.Now(), 60); len(got) != 1 || got[0] != 2_001 {
		t.Fatalf("sum = %v, want 2001", got)
	}
}

// The emulator's own metrics cannot grow the store past the series cap, and a
// user's series are always kept.
func TestSeriesCapOfAutoMetrics(t *testing.T) {
	const seriesCap = 100_000

	m, fc, _ := newClockMock()
	ctx := context.Background()

	batch := make([]driver.MetricDatum, seriesCap+10)
	for i := range batch {
		batch[i] = driver.MetricDatum{
			Namespace: lazyNS, MetricName: lazyMetric, Value: 1, Timestamp: fc.Now(), Dimensions: map[string]string{"id": fmt.Sprint(i)},
		}
	}

	requireNoError(t, m.AutoMetrics().PutMetricData(ctx, batch))
	putValue(t, m, fc, "Mine", 1)

	ids, err := m.ListMetricsDetailed(ctx)
	requireNoError(t, err)
	assertEqual(t, seriesCap+1, len(ids))

	names, err := m.ListMetrics(ctx, "Mine")
	requireNoError(t, err)
	assertEqual(t, 1, len(names))
}

// A put costs the same with 2,000 alarms on other metrics as with none.
func TestAlarmIndexKeepsPutsCheap(t *testing.T) {
	allocs := func(others int) float64 {
		m, fc, _ := newClockMock()

		for i := range others {
			cfg := lazyAlarm(fmt.Sprintf("other-%d", i), 60, "")
			cfg.MetricName = fmt.Sprintf("Other%d", i)
			requireNoError(t, m.CreateAlarm(context.Background(), cfg))
		}

		requireNoError(t, m.CreateAlarm(context.Background(), lazyAlarm("mine", 60, "")))

		return testing.AllocsPerRun(200, func() { putValue(t, m, fc, lazyNS, 1) })
	}

	if none, many := allocs(0), allocs(2_000); many > none+2 {
		t.Fatalf("a put allocates %v times with 2,000 alarms on other metrics, %v without", many, none)
	}
}

// The index follows every way an alarm comes, changes its metric and goes:
// create, update, restore and delete.
func TestAlarmIndexFollowsAlarms(t *testing.T) {
	ctx := context.Background()
	m, fc, _ := newClockMock()

	fires := func(m *Mock, ns, metric, alarm string) bool {
		t.Helper()
		fc.Advance(time.Hour)
		requireNoError(t, m.PutMetricData(ctx, []driver.MetricDatum{{Namespace: ns, MetricName: metric, Value: 100, Timestamp: fc.Now()}}))

		// Read the stored state: a describe would evaluate a due alarm.
		a, ok := m.alarms.Get(alarm)

		return ok && a.State == "ALARM"
	}

	cfg := lazyAlarm("a", 60, "notBreaching")
	requireNoError(t, m.CreateAlarm(ctx, cfg))

	if !fires(m, lazyNS, lazyMetric, "a") {
		t.Fatal("a put does not evaluate a new alarm")
	}

	cfg.MetricName = "Renamed"
	requireNoError(t, m.CreateAlarm(ctx, cfg))

	if !fires(m, lazyNS, "Renamed", "a") {
		t.Fatal("a put does not evaluate an alarm moved to its metric")
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	back := New(config.NewOptions(config.WithClock(fc)))
	requireNoError(t, back.Restore(ctx, seg))

	if got := back.metrics.Watchers(map[metricstore.Metric]bool{{Namespace: lazyNS, Name: "Renamed"}: true}); strings.Join(got, ",") != "a" {
		t.Fatalf("alarms on the metric after a restore = %v", got)
	}

	requireNoError(t, m.DeleteAlarm(ctx, "a"))

	for _, name := range []string{"Renamed", lazyMetric} {
		if got := m.metrics.Watchers(map[metricstore.Metric]bool{{Namespace: lazyNS, Name: name}: true}); len(got) != 0 {
			t.Fatalf("alarms on %s after the delete = %v", name, got)
		}
	}
}
