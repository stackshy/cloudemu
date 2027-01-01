package monitoring

import (
	"math"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const testDay = 24 * time.Hour

// sums reads the sum of each period of a metric in compartment A, from from to
// the end of the current minute.
func sums(t *testing.T, m *Mock, now, from time.Time, interval string) []float64 {
	t.Helper()

	out, err := m.SummarizeOCIMetrics(t.Context(), compartmentA, driver.OCIMetricQuery{
		Namespace: namespace, Query: "Latency[" + interval + "].sum()", StartTime: from, EndTime: now.Add(time.Minute),
	})
	require.NoError(t, err)

	if len(out) == 0 {
		return nil
	}

	require.Len(t, out, 1)

	return out[0].Values
}

// An alarm with a pending duration fires on the tick that finds the breach old
// enough, without a new datapoint, and once.
func TestTickFiresPendingAlarm(t *testing.T) {
	ctx := t.Context()
	m, clock, now := pendingMock(t)

	spec := alarmSpec(compartmentA, "slow", "Latency[5m].mean() > 80")
	spec.PendingDuration = "PT1M"

	alarm, err := m.CreateOCIAlarm(ctx, spec)
	require.NoError(t, err)

	post(t, m, compartmentA, "Latency", now, 95)

	status := func() string {
		got, err := m.GetOCIAlarm(ctx, alarm.ID)
		require.NoError(t, err)

		return got.Status
	}

	clock.Advance(59 * time.Second)
	assert.False(t, m.Tick(ctx, clock.Now()))
	assert.Equal(t, StatusOK, status(), "the breach is younger than the pending duration")

	clock.Advance(time.Second)
	assert.True(t, m.Tick(ctx, clock.Now()))
	assert.Equal(t, StatusFiring, status())

	assert.False(t, m.Tick(ctx, clock.Now()), "a second tick changes nothing")

	history, err := m.OCIAlarmHistory(ctx, alarm.ID, 0)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, now.Add(time.Minute), history[0].Timestamp)
}

// The saved breach goes on after a restore: the pending duration does not start
// again.
func TestTickFiresAfterRestore(t *testing.T) {
	ctx := t.Context()
	m, clock, now := pendingMock(t)

	spec := alarmSpec(compartmentA, "slow", "Latency[5m].mean() > 80")
	spec.PendingDuration = "PT2M"

	alarm, err := m.CreateOCIAlarm(ctx, spec)
	require.NoError(t, err)

	post(t, m, compartmentA, "Latency", now, 95)
	clock.Advance(time.Minute)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	back := New(m.opts)
	require.NoError(t, back.Restore(ctx, seg))
	clock.Advance(time.Minute)
	assert.True(t, back.Tick(ctx, clock.Now()))

	got, err := back.GetOCIAlarm(ctx, alarm.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusFiring, got.Status)
}

func TestTickRunsAfterTheProducers(t *testing.T) {
	m, _ := newMock(t)

	assert.Equal(t, config.TickPhaseMonitor, m.TickPhase())
}

// An alarm recovers on a tick once the breaching data has left its window and
// newer data does not breach.
func TestTickRecoversAlarm(t *testing.T) {
	ctx := t.Context()
	m, clock, now := pendingMock(t)

	alarm, err := m.CreateOCIAlarm(ctx, alarmSpec(compartmentA, "fast", "Latency[1m].max() > 80"))
	require.NoError(t, err)

	post(t, m, compartmentA, "Latency", now, 95)
	clock.Advance(time.Minute)
	post(t, m, compartmentA, "Latency", clock.Now(), 5)

	got, err := m.GetOCIAlarm(ctx, alarm.ID)
	require.NoError(t, err)
	require.Equal(t, StatusFiring, got.Status, "the breaching minute is still in the window")

	clock.Advance(time.Minute)
	assert.True(t, m.Tick(ctx, clock.Now()))

	got, err = m.GetOCIAlarm(ctx, alarm.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusOK, got.Status)
}

// OCI Monitoring keeps a metric at one minute for 90 days, then drops it.
func TestRetentionOneMinuteFor90Days(t *testing.T) {
	ctx := t.Context()
	m, clock, start := pendingMock(t)

	for range 6 {
		post(t, m, compartmentA, "Latency", clock.Now(), 2)
		clock.Advance(20 * time.Second)
	}

	for _, age := range []time.Duration{time.Hour, 30 * testDay, 90 * testDay} {
		clock.Set(start.Add(age))
		assert.Equal(t, []float64{6, 6}, sums(t, m, clock.Now(), start.Add(10*time.Second), "1m"), "after %v", age)
	}

	clock.Set(start.Add(90*testDay + time.Second))
	assert.Equal(t, []float64{6}, sums(t, m, clock.Now(), start, "1m"), "the first minute is past the retention")

	clock.Set(start.Add(91 * testDay))
	assert.Empty(t, sums(t, m, clock.Now(), start, "24h"))

	metrics, err := m.ListOCIMetrics(ctx, compartmentA, driver.OCIMetricFilter{})
	require.NoError(t, err)
	assert.Empty(t, metrics)
}

// A tick drops the data of a series nobody reads or writes, and says so.
func TestRetentionOnTick(t *testing.T) {
	m, clock, now := pendingMock(t)
	post(t, m, compartmentA, "Latency", now, 1)

	assert.False(t, m.Tick(t.Context(), clock.Now()))
	clock.Advance(91 * testDay)
	assert.True(t, m.Tick(t.Context(), clock.Now()))
}

// 20,000 datapoints of one minute take no more state than one datapoint of
// statistics, and come back with their count.
func TestRetentionBoundsTheSnapshot(t *testing.T) {
	const (
		points   = 20_000
		maxState = 2 << 10
	)

	ctx := t.Context()
	m, _, now := pendingMock(t)

	for range points {
		require.NoError(t, m.PostServiceMetricData(ctx, compartmentA, []driver.MetricDatum{{
			Namespace: namespace, MetricName: "Latency", Value: 1,
		}}))
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(seg.State), maxState)

	back := New(m.opts)
	require.NoError(t, back.Restore(ctx, seg))
	assert.Equal(t, []float64{points}, sums(t, back, now, now, "1m"))
}

// Series that differ only in compartment or resource group stay apart, and
// neither shows up as a dimension.
func TestRetentionKeepsSeriesApart(t *testing.T) {
	ctx := t.Context()
	m, _, _ := pendingMock(t)
	datum := []driver.MetricDatum{{Namespace: namespace, MetricName: "Latency", Value: 1, Dimensions: map[string]string{"host": "a"}}}

	for compartment, groups := range map[string][]string{compartmentA: {"", "g1", "g2"}, compartmentB: {"g1"}} {
		for _, g := range groups {
			require.NoError(t, m.PostMetricData(ctx, compartment, g, datum))
		}
	}

	all, err := m.ListOCIMetrics(ctx, compartmentA, driver.OCIMetricFilter{})
	require.NoError(t, err)
	require.Len(t, all, 3)

	for i := range all {
		assert.Equal(t, map[string]string{"host": "a"}, all[i].Dimensions)
	}

	one, err := m.ListOCIMetrics(ctx, compartmentA, driver.OCIMetricFilter{ResourceGroup: "g2"})
	require.NoError(t, err)
	require.Len(t, one, 1)
	assert.Equal(t, "g2", one[0].ResourceGroup)
	assert.Equal(t, map[string]string{"host": "a"}, datum[0].Dimensions, "the caller's map is not changed")
}

// A call over a PostMetricData limit is refused as a whole; a sibling service's
// metrics have no limits.
func TestPostMetricDataLimits(t *testing.T) {
	ctx := t.Context()
	m, _, now := pendingMock(t)

	datum := func(edit func(d *driver.MetricDatum)) driver.MetricDatum {
		d := driver.MetricDatum{Namespace: namespace, MetricName: "Latency", Value: 1, Timestamp: now}
		edit(&d)

		return d
	}

	streams := make([]driver.MetricDatum, 0, 51)
	for i := range cap(streams) {
		streams = append(streams, datum(func(d *driver.MetricDatum) { d.Dimensions = map[string]string{"n": strconv.Itoa(i)} }))
	}

	dims := map[string]string{}
	for i := range 21 {
		dims["k"+strconv.Itoa(i)] = "v"
	}

	for name, data := range map[string][]driver.MetricDatum{
		"51 streams":        streams,
		"21 dimensions":     {datum(func(d *driver.MetricDatum) { d.Dimensions = dims })},
		"2 hours old":       {datum(func(d *driver.MetricDatum) { d.Timestamp = now.Add(-2 * time.Hour) })},
		"10 minutes ahead":  {datum(func(d *driver.MetricDatum) { d.Timestamp = now.Add(10 * time.Minute) })},
		"not a number":      {datum(func(d *driver.MetricDatum) { d.Value = math.NaN() })},
		"one bad among two": {datum(func(*driver.MetricDatum) {}), datum(func(d *driver.MetricDatum) { d.Dimensions = dims })},
	} {
		t.Run(name, func(t *testing.T) {
			err := m.PostMetricData(ctx, compartmentA, "", data)
			require.True(t, cerrors.IsInvalidArgument(err), "error = %v", err)

			stored, err := m.ListOCIMetrics(ctx, compartmentA, driver.OCIMetricFilter{})
			require.NoError(t, err)
			assert.Empty(t, stored)
		})
	}

	require.NoError(t, m.PostMetricData(ctx, compartmentA, "", streams[:50]))
	require.NoError(t, m.PostServiceMetricData(ctx, compartmentB, streams))
}

// Posts, ticks, reads, updates and snapshots run at once and lose no datapoint.
func TestTickConcurrentUse(t *testing.T) {
	const workers, posts = 4, 100

	ctx := t.Context()
	m, clock, now := pendingMock(t)

	alarm, err := m.CreateOCIAlarm(ctx, alarmSpec(compartmentA, "busy", "Latency[1m].sum() > 399"))
	require.NoError(t, err)

	var wg sync.WaitGroup

	for range workers {
		wg.Go(func() {
			for range posts {
				assert.NoError(t, m.PostMetricData(ctx, compartmentA, "", []driver.MetricDatum{{
					Namespace: namespace, MetricName: "Latency", Value: 1,
				}}))
			}
		})
	}

	wg.Go(func() {
		for range posts {
			m.Tick(ctx, clock.Now())

			_, err := snapshottest.Take(ctx, m, snapshot.Options{})
			assert.NoError(t, err)
		}
	})

	wg.Wait()

	assert.Equal(t, []float64{workers * posts}, sums(t, m, now, now, "1m"))

	got, err := m.GetOCIAlarm(ctx, alarm.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusFiring, got.Status)
}
