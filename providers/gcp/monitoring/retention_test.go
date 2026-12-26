package monitoring

import (
	"context"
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

const (
	testDay     = 24 * time.Hour
	testProject = "test-project"
	testMetric  = "custom.googleapis.com/app/requests"
	testFilter  = `metric.type="` + testMetric + `" AND resource.type="global"`
)

// point is a write of one GAUGE point of testMetric for a host.
func point(at time.Time, v float64, host string) driver.GCPTimeSeries {
	return driver.GCPTimeSeries{
		MetricType: testMetric, MetricLabels: map[string]string{"host": host}, ResourceType: "global",
		Points: []driver.GCPPoint{{EndTime: at, Value: driver.GCPValue{Double: &v}}},
	}
}

func writePoint(t *testing.T, m *Mock, clk *config.FakeClock, v float64, host string) {
	t.Helper()
	require.NoError(t, m.GCPWriteTimeSeries(context.Background(), testProject, []driver.GCPTimeSeries{point(clk.Now(), v, host)}))
}

// rawPoints lists the points of the only series a filter selects, oldest first.
func rawPoints(t *testing.T, m *Mock, clk *config.FakeClock, filter string) (times []time.Time, values []float64) {
	t.Helper()

	series, err := m.GCPListTimeSeries(context.Background(), &driver.GCPTimeSeriesQuery{
		Project: testProject, Filter: filter, StartTime: clk.Now().Add(-1000 * testDay), EndTime: clk.Now(),
	})
	require.NoError(t, err)

	if len(series) == 0 {
		return nil, nil
	}

	require.Len(t, series, 1)

	for i := len(series[0].Points) - 1; i >= 0; i-- {
		p := &series[0].Points[i]
		times, values = append(times, p.EndTime), append(values, numberOf(&p.Value))
	}

	return times, values
}

// A user-written metric keeps each point for 6 weeks, then one point of each 10
// minutes, and ends after 24 months.
func TestRetentionUserMetric(t *testing.T) {
	m, clk := newTestMock()
	start := clk.Now()

	var written []time.Time

	for i := range 8 {
		clk.Set(start.Add(time.Duration(i)*3*time.Minute + 7*time.Second))
		written = append(written, clk.Now())
		writePoint(t, m, clk, float64(i), "a")
	}

	clk.Set(start.Add(42 * testDay))
	times, values := rawPoints(t, m, clk, testFilter)
	assert.Equal(t, written, times)
	assert.Equal(t, []float64{0, 1, 2, 3, 4, 5, 6, 7}, values)

	clk.Set(start.Add(43 * testDay))

	// Minutes 0-9, 10-19 and 20-29 hold points 0-3, 4-6 and 7.
	times, values = rawPoints(t, m, clk, testFilter)
	assert.Equal(t, []time.Time{written[3], written[6], written[7]}, times)
	assert.Equal(t, []float64{3, 6, 7}, values)

	clk.Set(start.Add(731 * testDay))
	times, _ = rawPoints(t, m, clk, testFilter)
	assert.Empty(t, times)
}

// The metrics of the large services stay for 24 months, those of any other
// Google Cloud service for 6 weeks. Both are kept by the minute.
func TestRetentionServiceMetrics(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	start := clk.Now()
	auto := m.AutoMetrics()

	const (
		large = `metric.type="storage.googleapis.com/api/request_count"`
		other = `metric.type="pubsub.googleapis.com/topic/send_message_operation_count"`
	)

	for range 30 {
		require.NoError(t, auto.PutMetricData(ctx, []driver.MetricDatum{
			{Namespace: "storage.googleapis.com", MetricName: "api/request_count", Value: 1},
			{Namespace: "pubsub.googleapis.com", MetricName: "topic/send_message_operation_count", Value: 1},
		}))
		clk.Advance(3 * time.Second)
	}

	for _, filter := range []string{large, other} {
		times, values := rawPoints(t, m, clk, filter)
		assert.Equal(t, []time.Time{start, start.Add(time.Minute)}, times, filter)
		assert.Equal(t, []float64{20, 10}, values, filter)
	}

	clk.Set(start.Add(43 * testDay))

	_, values := rawPoints(t, m, clk, large)
	assert.Equal(t, []float64{30}, values)

	_, values = rawPoints(t, m, clk, other)
	assert.Empty(t, values)

	clk.Set(start.Add(731 * testDay))

	_, values = rawPoints(t, m, clk, large)
	assert.Empty(t, values)
}

// A tick drops the data of a series nobody reads or writes, and says so.
func TestRetentionOnTick(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	require.NoError(t, m.PutMetricData(ctx, []driver.MetricDatum{{Namespace: "app", MetricName: "jobs", Value: 1}}))

	assert.False(t, m.Tick(ctx, clk.Now()))
	clk.Advance(43 * testDay)
	assert.True(t, m.Tick(ctx, clk.Now()))

	names, err := m.ListMetrics(ctx, "app")
	require.NoError(t, err)
	assert.Empty(t, names)
}

// 50,000 requests of one minute take no more state than one point.
func TestRetentionBoundsTheSnapshot(t *testing.T) {
	const maxState = 2 << 10

	ctx := context.Background()
	m, clk := newTestMock()
	auto := m.AutoMetrics()

	for range 50_000 {
		require.NoError(t, auto.PutMetricData(ctx, []driver.MetricDatum{
			{Namespace: "storage.googleapis.com", MetricName: "api/request_count", Value: 1, Timestamp: clk.Now()},
		}))
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(seg.State), maxState)

	back, _ := newTestMock()
	require.NoError(t, back.Restore(ctx, seg))

	_, values := rawPoints(t, back, clk, `metric.type="storage.googleapis.com/api/request_count"`)
	assert.Equal(t, []float64{50_000}, values)
}

// Every value type comes back from a snapshot with its own start time.
func TestRetentionSnapshotKeepsTypedPoints(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	end := clk.Now().Add(1500 * time.Millisecond)
	start := end.Add(-time.Hour)

	big, yes, text := int64(1)<<62+1, true, "up"
	want := map[string]driver.GCPPoint{
		"int":  {StartTime: start, EndTime: end, Value: driver.GCPValue{Int64: &big}},
		"bool": {StartTime: end, EndTime: end, Value: driver.GCPValue{Bool: &yes}},
		"text": {StartTime: end, EndTime: end, Value: driver.GCPValue{String: &text}},
	}

	for name, p := range want {
		kind := kindGauge
		if name == "int" {
			kind = kindCumulative
		}

		require.NoError(t, m.GCPWriteTimeSeries(ctx, testProject, []driver.GCPTimeSeries{{
			MetricType: "custom.googleapis.com/" + name, ResourceType: "global", MetricKind: kind, Points: []driver.GCPPoint{p},
		}}))
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	back, _ := newTestMock()
	require.NoError(t, back.Restore(ctx, seg))

	for name, p := range want {
		got, err := back.GCPListTimeSeries(ctx, &driver.GCPTimeSeriesQuery{
			Project: testProject, Filter: `metric.type="custom.googleapis.com/` + name + `"`, EndTime: end,
		})
		require.NoError(t, err)
		require.Len(t, got, 1, name)
		assert.Equal(t, []driver.GCPPoint{p}, got[0].Points, name)
	}
}

// One series takes a point in 5 seconds, in order, also after a restore. A
// refused point is not stored, and other series are not affected.
func TestWriteRatePerSeries(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	start := clk.Now()
	writePoint(t, m, clk, 1, "a")

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	back, _ := newTestMock()
	require.NoError(t, back.Restore(ctx, seg))

	for name, mock := range map[string]*Mock{"live": m, "restored": back} {
		write := func(after time.Duration, host string) error {
			return mock.GCPWriteTimeSeries(ctx, testProject, []driver.GCPTimeSeries{point(start.Add(after), 2, host)})
		}

		err := write(5*time.Second-time.Nanosecond, "a")
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: too fast: %v", name, err)
		assert.ErrorContains(t, err, "more frequently", name)

		err = write(-time.Minute, "a")
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: out of order: %v", name, err)
		assert.ErrorContains(t, err, "written in order", name)

		require.NoError(t, write(time.Second, "b"), name)
		require.NoError(t, write(5*time.Second, "a"), name)

		got := mock.metrics.Match("custom.googleapis.com", "", nil)
		assert.Len(t, got, 2, name)
	}
}

// Writes, reads, ticks and snapshots run at once and lose no write.
func TestRetentionConcurrentUse(t *testing.T) {
	const workers, puts = 4, 200

	ctx := context.Background()
	m, clk := newTestMock()

	var wg sync.WaitGroup

	for w := range workers {
		wg.Go(func() {
			host := string(rune('a' + w))

			for i := range puts {
				p := point(clk.Now().Add(time.Duration(i-puts)*5*time.Second), 1, host)
				assert.NoError(t, m.GCPWriteTimeSeries(ctx, testProject, []driver.GCPTimeSeries{p}))
				assert.NoError(t, m.AutoMetrics().PutMetricData(ctx, []driver.MetricDatum{
					{Namespace: "storage.googleapis.com", MetricName: "api/request_count", Value: 1},
				}))
			}
		})
	}

	wg.Go(func() {
		for range puts {
			m.Tick(ctx, clk.Now())

			_, err := m.GCPListTimeSeries(ctx, &driver.GCPTimeSeriesQuery{Project: testProject, Filter: testFilter, EndTime: clk.Now()})
			assert.NoError(t, err)

			_, err = snapshottest.Take(ctx, m, snapshot.Options{})
			assert.NoError(t, err)
		}
	})

	wg.Wait()

	_, values := rawPoints(t, m, clk, `metric.type="storage.googleapis.com/api/request_count"`)
	assert.Equal(t, []float64{workers * puts}, values)

	series, err := m.GCPListTimeSeries(ctx, &driver.GCPTimeSeriesQuery{
		Project: testProject, Filter: testFilter, StartTime: clk.Now().Add(-testDay), EndTime: clk.Now(),
	})
	require.NoError(t, err)
	require.Len(t, series, workers)

	for i := range series {
		assert.Len(t, series[i].Points, puts)
	}
}
