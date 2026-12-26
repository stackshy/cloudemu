package monitor

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	testDay = 24 * time.Hour
	blobNS  = "Microsoft.Storage/storageAccounts"
)

func appDatum(at time.Time, v float64) driver.MetricDatum {
	return driver.MetricDatum{Namespace: "App", MetricName: "Requests", Value: v, Unit: "Count", Timestamp: at}
}

// appSums reads the Sum of each period of the test metric from from to now.
func appSums(t *testing.T, m *Mock, clk *config.FakeClock, from time.Time, period int) []float64 {
	t.Helper()

	res, err := m.GetMetricData(context.Background(), driver.GetMetricInput{
		Namespace: "App", MetricName: "Requests", StartTime: from, EndTime: clk.Now().Add(time.Minute), Period: period, Stat: "Sum",
	})
	require.NoError(t, err)

	return res.Values
}

// Azure Monitor keeps a metric at one minute for 93 days, then drops it.
func TestRetentionOneMinuteFor93Days(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	start := clk.Now()

	for range 6 {
		require.NoError(t, m.PutMetricData(ctx, []driver.MetricDatum{appDatum(clk.Now(), 2)}))
		clk.Advance(20 * time.Second)
	}

	for _, age := range []time.Duration{time.Hour, 30 * testDay, 93 * testDay} {
		clk.Set(start.Add(age))
		assert.Equal(t, []float64{6, 6}, appSums(t, m, clk, start, 60), "after %v", age)
		assert.Equal(t, []float64{12}, appSums(t, m, clk, start.Add(30*time.Second), 3600), "after %v, from the middle of a minute", age)
	}

	clk.Set(start.Add(93*testDay + time.Second))
	assert.Equal(t, []float64{6}, appSums(t, m, clk, start, 60), "the first minute is past the retention")

	clk.Set(start.Add(94 * testDay))
	assert.Empty(t, appSums(t, m, clk, start, 86400))

	names, err := m.ListMetrics(ctx, "App")
	require.NoError(t, err)
	assert.Empty(t, names)
}

// A tick drops the data of a series nobody reads or writes, and says so.
func TestRetentionOnTick(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	require.NoError(t, m.PutMetricData(ctx, []driver.MetricDatum{appDatum(clk.Now(), 1)}))

	assert.False(t, m.Tick(ctx, clk.Now()))
	clk.Advance(94 * testDay)
	assert.True(t, m.Tick(ctx, clk.Now()))
}

// A write without a timestamp is stored under the time it is received.
func TestRetentionStampsMissingTimestamps(t *testing.T) {
	m, clk := newTestMock()
	require.NoError(t, m.PutMetricData(context.Background(), []driver.MetricDatum{appDatum(time.Time{}, 3)}))

	assert.Equal(t, []float64{3}, appSums(t, m, clk, clk.Now(), 60))
}

// 50,000 datapoints of one minute, as the blob service sends them, take no more
// state than one datapoint of statistics.
func TestRetentionBoundsTheSnapshot(t *testing.T) {
	const maxState = 2 << 10

	ctx := context.Background()
	m, clk := newTestMock()
	auto := m.AutoMetrics()

	for range 50_000 {
		require.NoError(t, auto.PutMetricData(ctx, []driver.MetricDatum{appDatum(clk.Now(), 1)}))
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(seg.State), maxState)

	back := New(config.NewOptions(config.WithClock(clk)))
	require.NoError(t, back.Restore(ctx, seg))
	assert.Equal(t, []float64{50_000}, appSums(t, back, clk, clk.Now(), 60))
}

// Writes, reads, ticks and snapshots run at once and lose no write.
func TestRetentionConcurrentUse(t *testing.T) {
	const workers, puts = 4, 200

	ctx := context.Background()
	m, clk := newTestMock()
	require.NoError(t, m.CreateAlarm(ctx, driver.AlarmConfig{
		Name: "busy", Namespace: "App", MetricName: "Requests", Stat: "Sum", Period: 60, EvaluationPeriods: 1,
		ComparisonOperator: "GreaterThanThreshold", Threshold: workers*puts - 1,
	}))

	var wg sync.WaitGroup

	for w := range workers {
		wg.Go(func() {
			var mon driver.Monitoring = m
			if w%2 == 0 {
				mon = m.AutoMetrics()
			}

			for range puts {
				assert.NoError(t, mon.PutMetricData(ctx, []driver.MetricDatum{appDatum(clk.Now(), 1)}))
			}
		})
	}

	wg.Go(func() {
		for range puts {
			m.Tick(ctx, clk.Now())
			appSums(t, m, clk, clk.Now(), 60)

			_, err := snapshottest.Take(ctx, m, snapshot.Options{})
			assert.NoError(t, err)
		}
	})

	wg.Wait()

	assert.Equal(t, []float64{workers * puts}, appSums(t, m, clk, clk.Now(), 60))

	// Read the stored state: the last put, not a read, has to fire the alert.
	a, ok := m.alarms.Get("busy")
	require.True(t, ok)
	assert.Equal(t, alarmeval.StateAlarm, a.State)
}

// A custom metric over a limit is refused and nothing of the call is stored.
func TestQuotaCustomMetricShape(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	dims := func(n int) map[string]string {
		out := map[string]string{}
		for i := range n {
			out[fmt.Sprint(i)] = "v"
		}

		return out
	}

	long := strings.Repeat("é", 257)

	for name, change := range map[string]func(*driver.MetricDatum){
		"11 dimension keys":    func(d *driver.MetricDatum) { d.Dimensions = dims(11) },
		"long namespace":       func(d *driver.MetricDatum) { d.Namespace = long },
		"long name":            func(d *driver.MetricDatum) { d.MetricName = long },
		"long dimension key":   func(d *driver.MetricDatum) { d.Dimensions = map[string]string{long: "v"} },
		"long dimension value": func(d *driver.MetricDatum) { d.Dimensions = map[string]string{"k": long} },
		"value NaN":            func(d *driver.MetricDatum) { d.Value = math.NaN() },
		"infinite sum": func(d *driver.MetricDatum) {
			d.StatisticValues = &driver.StatisticSet{SampleCount: 1, Sum: math.Inf(1)}
		},
	} {
		bad := appDatum(clk.Now(), 1)
		change(&bad)

		err := m.PutMetricData(ctx, []driver.MetricDatum{appDatum(clk.Now(), 1), bad})
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
	}

	names, err := m.ListMetrics(ctx, "App")
	require.NoError(t, err)
	assert.Empty(t, names, "a refused call stored data")

	fits := appDatum(clk.Now(), 1)
	fits.Dimensions = dims(10)
	fits.Dimensions["0"] = strings.Repeat("é", 256)
	require.NoError(t, m.PutMetricData(ctx, []driver.MetricDatum{fits}))
}

// A subscription has 50,000 active custom series; the next new one is
// throttled until others had no value for 12 hours. Platform metrics and the
// series that are already active are not affected.
func TestQuotaActiveSeries(t *testing.T) {
	const limit = 50_000

	ctx := context.Background()
	m, clk := newTestMock()

	series := func(ns string, i int) driver.MetricDatum {
		d := appDatum(clk.Now(), 1)
		d.Namespace, d.Dimensions = ns, map[string]string{"id": fmt.Sprint(i)}

		return d
	}

	full := make([]driver.MetricDatum, limit)
	for i := range full {
		full[i] = series("App", i)
	}

	require.NoError(t, m.PutMetricData(ctx, full))

	err := m.PutMetricData(ctx, []driver.MetricDatum{series("App", 0), series("App", limit)})
	require.True(t, cerrors.IsThrottled(err), "series %d: %v", limit+1, err)

	require.NoError(t, m.PutMetricData(ctx, []driver.MetricDatum{series("App", 0)}), "an active series")
	require.NoError(t, m.PutMetricData(ctx, []driver.MetricDatum{series("Microsoft.Web/sites", 1)}), "a platform metric")
	require.NoError(t, m.AutoMetrics().PutMetricData(ctx, []driver.MetricDatum{series("App", limit+1)}), "the emulator's own metric")

	clk.Advance(12*time.Hour + time.Second)
	require.NoError(t, m.PutMetricData(ctx, []driver.MetricDatum{series("App", limit)}), "after 12 quiet hours")
}

// The index follows every way an alert comes, changes its metrics and goes:
// create, criteria, update, restore and delete.
func TestAlertIndexFollowsAlerts(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()

	watched := func(m *Mock, metric string) string {
		return strings.Join(m.metrics.Watchers(map[metricstore.Metric]bool{{Namespace: "App", Name: metric}: true}), ",")
	}

	rule := func(metric string) driver.AlarmConfig {
		return driver.AlarmConfig{
			Name: "a", Namespace: "App", MetricName: metric, Stat: "Sum", Period: 60, EvaluationPeriods: 1,
			ComparisonOperator: "GreaterThanThreshold", Threshold: 5,
		}
	}

	require.NoError(t, m.CreateAlarm(ctx, rule("One")))
	assert.Equal(t, "a", watched(m, "One"))

	require.NoError(t, m.CreateAlarmAllOf(ctx, []driver.AlarmConfig{rule("Two"), rule("Three")}))
	assert.Empty(t, watched(m, "One"))
	assert.Equal(t, "a", watched(m, "Two"))
	assert.Equal(t, "a", watched(m, "Three"))

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	back := New(config.NewOptions(config.WithClock(clk)))
	require.NoError(t, back.Restore(ctx, seg))

	require.NoError(t, back.PutMetricData(ctx, []driver.MetricDatum{
		{Namespace: "App", MetricName: "Two", Value: 9}, {Namespace: "App", MetricName: "Three", Value: 9},
	}))

	// Read the stored state: a describe would evaluate a due alert.
	a, ok := back.alarms.Get("a")
	require.True(t, ok)
	assert.Equal(t, alarmeval.StateAlarm, a.State, "a put after a restore evaluates the alert")

	require.NoError(t, m.DeleteAlarm(ctx, "a"))
	assert.Empty(t, watched(m, "Two")+watched(m, "Three"))
}

// The stored minutes give an alert the same answer at every second of a minute.
func TestAlertAtEverySecondOfAMinute(t *testing.T) {
	ctx := context.Background()

	for _, sec := range []int{0, 1, 30, 59} {
		m, clk := newTestMock()
		require.NoError(t, m.CreateAlarm(ctx, driver.AlarmConfig{
			Name: "a", Namespace: "App", MetricName: "Requests", Stat: "Sum", Period: 120, EvaluationPeriods: 1,
			ComparisonOperator: "GreaterThanThreshold", Threshold: 5,
		}))

		clk.Advance(time.Duration(sec) * time.Second)
		require.NoError(t, m.PutMetricData(ctx, []driver.MetricDatum{appDatum(clk.Now(), 9)}))
		assert.Equal(t, "ALARM", ruleState(t, m, "a"), "at second %d", sec)

		clk.Advance(time.Minute)
		assert.Equal(t, "ALARM", ruleState(t, m, "a"), "a minute after second %d", sec)

		clk.Advance(time.Minute)
		assert.Equal(t, "INSUFFICIENT_DATA", ruleState(t, m, "a"), "two minutes after second %d", sec)
	}
}

// The blob service names only the container of its metrics. A read and an alert
// on the storage account see the containers of that account and no other.
func TestAlertAndReadOfAStorageAccount(t *testing.T) {
	const accounts = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Storage/storageAccounts/"

	ctx := context.Background()
	m, clk := newTestMock()

	for name, account := range map[string]string{"shop": "shopacct", "default": "cloudemu", "other": "otheracct"} {
		require.NoError(t, m.CreateAlarm(ctx, driver.AlarmConfig{
			Name: name, Namespace: blobNS, MetricName: "Transactions", Dimensions: map[string]string{"resourceId": accounts + account},
			Stat: "Sum", Period: 60, EvaluationPeriods: 1, ComparisonOperator: "GreaterThanThreshold", Threshold: 2,
		}))
	}

	for container, v := range map[string]float64{"shopacct/a": 2, "shopacct/b": 1, "plain": 7} {
		require.NoError(t, m.AutoMetrics().PutMetricData(ctx, []driver.MetricDatum{{
			Namespace: blobNS, MetricName: "Transactions", Value: v, Unit: "Count", Dimensions: map[string]string{"containerName": container},
			Timestamp: clk.Now(),
		}}))
	}

	for account, want := range map[string][]float64{"shopacct": {3}, "ShopAcct": {3}, "cloudemu": {7}, "otheracct": {}} {
		res, err := m.GetMetricData(ctx, driver.GetMetricInput{
			Namespace: blobNS, MetricName: "Transactions", Dimensions: map[string]string{"resourceId": accounts + account},
			StartTime: clk.Now(), EndTime: clk.Now().Add(time.Minute), Period: 60, Stat: "Sum",
		})
		require.NoError(t, err)
		assert.Equal(t, want, res.Values, account)
	}

	assert.Equal(t, "ALARM", ruleState(t, m, "shop"))
	assert.Equal(t, "ALARM", ruleState(t, m, "default"))
	assert.Equal(t, "INSUFFICIENT_DATA", ruleState(t, m, "other"))
}
