package cloudwatch

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const testSourceNamespace = "AWS/Source"

// fakeSource serves settable values. It calls back into the mock, which
// deadlocks when a source is read under a lock.
type fakeSource struct {
	m *Mock

	mu   sync.Mutex
	data []driver.MetricDatum
}

func (f *fakeSource) Metrics(ctx context.Context) []driver.MetricDatum {
	_, _ = f.m.AlarmTags(ctx, "none")
	_ = f.m.RemoveAlarmTags(ctx, "none", nil)

	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.data)
}

func (f *fakeSource) set(data ...driver.MetricDatum) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.data = data
}

func newSourced(t *testing.T) (*Mock, *fakeSource, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, time.March, 4, 12, 0, 30, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))
	src := &fakeSource{m: m}
	src.set(usage("a", 40), usage("b", 80), driver.MetricDatum{MetricName: "Free", Value: 0, Unit: "Count"})
	m.SetMetricSource(testSourceNamespace, src)

	return m, src, clock
}

func usage(id string, value float64) driver.MetricDatum {
	return driver.MetricDatum{
		MetricName: "Usage", Value: value, Unit: "Percent", Dimensions: map[string]string{"Id": id, "Family": "IPv4"},
	}
}

// TestMetricSourceMergedAndFiltered: the metrics of a source are listed and
// read next to the ones that were put, by namespace, name, dimensions, unit
// and time.
func TestMetricSourceMergedAndFiltered(t *testing.T) {
	ctx := t.Context()
	m, _, clock := newSourced(t)
	now := clock.Now()

	requireNoError(t, m.PutMetricData(ctx, []driver.MetricDatum{{Namespace: "App", MetricName: "Requests", Value: 1}}))

	names, err := m.ListMetrics(ctx, testSourceNamespace)
	requireNoError(t, err)

	if want := []string{"Free", "Usage"}; !slices.Equal(names, want) {
		t.Errorf("ListMetrics = %v, want %v", names, want)
	}

	names, err = m.ListMetrics(ctx, "App")
	requireNoError(t, err)

	if want := []string{"Requests"}; !slices.Equal(names, want) {
		t.Errorf("ListMetrics of another namespace = %v, want %v", names, want)
	}

	all, err := m.ListMetricsDetailed(ctx)
	requireNoError(t, err)

	active, err := m.ListMetricsActive(ctx, time.Hour)
	requireNoError(t, err)

	for name, got := range map[string][]driver.MetricIdentifier{"detailed": all, "active": active} {
		if len(got) != 4 || got[0].Namespace != "App" || got[1].Namespace != testSourceNamespace {
			t.Errorf("%s list = %+v, want the put metric and three sourced ones", name, got)
		}
	}

	for _, c := range []struct {
		name       string
		dims       map[string]string
		unit       string
		start, end time.Time
		want       []float64
	}{
		{"exact dimensions", map[string]string{"Id": "b", "Family": "IPv4"}, "", now.Add(-time.Hour), now, []float64{80}},
		{"some dimensions", map[string]string{"Id": "b"}, "Percent", now.Add(-time.Hour), now.Add(time.Hour), []float64{80}},
		{"no such dimension", map[string]string{"Id": "c"}, "", now.Add(-time.Hour), now, []float64{}},
		{"another unit", map[string]string{"Id": "b"}, "Count", now.Add(-time.Hour), now, []float64{}},
		{"end rounded to the minute", map[string]string{"Id": "a"}, "", now.Add(-time.Hour), now.Truncate(time.Minute), []float64{40}},
		{"past range", map[string]string{"Id": "a"}, "", now.Add(-2 * time.Hour), now.Add(-time.Hour), []float64{}},
		{"future range", map[string]string{"Id": "a"}, "", now.Add(time.Hour), now.Add(2 * time.Hour), []float64{}},
	} {
		in := driver.GetMetricInput{
			Namespace: testSourceNamespace, MetricName: "Usage", Dimensions: c.dims, Unit: c.unit,
			StartTime: c.start, EndTime: c.end, Period: 60, Stat: "Average",
		}

		res, err := m.GetMetricData(ctx, in)
		requireNoError(t, err)

		if !slices.Equal(res.Values, c.want) {
			t.Errorf("%s: values = %v, want %v", c.name, res.Values, c.want)
		}
	}

	in := &driver.GetMetricInput{Namespace: testSourceNamespace, MetricName: "Free", StartTime: now.Add(-time.Hour), EndTime: now, Period: 60}
	if got := m.MetricUnits(ctx, in); !slices.Equal(got, []string{"Count"}) {
		t.Errorf("MetricUnits = %v, want [Count]", got)
	}
}

// TestMetricSourceAlarm: metric and math alarms compare the current value of a
// source, also over several periods.
func TestMetricSourceAlarm(t *testing.T) {
	ctx := t.Context()
	m, src, clock := newSourced(t)

	plain := driver.AlarmConfig{
		Name: "plain", Namespace: testSourceNamespace, MetricName: "Usage", Dimensions: map[string]string{"Id": "b", "Family": "IPv4"},
		ComparisonOperator: "GreaterThanThreshold", Threshold: 70, Period: 60, EvaluationPeriods: 3, Stat: "Average",
		TreatMissingData: "notBreaching",
	}
	math := driver.AlarmConfig{
		Name: "math", ComparisonOperator: "GreaterThanThreshold", Threshold: 140, EvaluationPeriods: 3, TreatMissingData: "notBreaching",
		Metrics: []driver.MetricDataQuery{
			{ID: "e1", Expression: "m1 * 2", Period: 60},
			{ID: "m1", ReturnData: new(bool), MetricStat: &driver.MetricStat{
				Namespace: testSourceNamespace, MetricName: "Usage", Dimensions: plain.Dimensions, Period: 60, Stat: "Average",
			}},
		},
	}

	requireNoError(t, m.CreateAlarm(ctx, plain))
	requireNoError(t, m.CreateAlarm(ctx, math))

	wantStates := func(when, want string) {
		t.Helper()

		alarms, err := m.DescribeAlarms(ctx, []string{"plain", "math"})
		requireNoError(t, err)

		if len(alarms) != 2 {
			t.Fatalf("%s: %d alarms, want 2", when, len(alarms))
		}

		for i := range alarms {
			if alarms[i].State != want {
				t.Errorf("%s: %s is %s, want %s (%s)", when, alarms[i].Name, alarms[i].State, want, alarms[i].StateReason)
			}
		}
	}

	wantStates("high value", stateAlarm)

	src.set(usage("b", 10))
	clock.Advance(5 * time.Minute)
	wantStates("low value", stateOK)

	src.set()
	clock.Advance(5 * time.Minute)
	m.Tick(ctx, clock.Now())
	wantStates("metric gone", stateOK)
}

// TestMetricSourceConcurrent reads, puts and evaluates at once.
func TestMetricSourceConcurrent(t *testing.T) {
	ctx := t.Context()
	m, src, clock := newSourced(t)
	now := clock.Now()

	requireNoError(t, m.CreateAlarm(ctx, driver.AlarmConfig{
		Name: "a", Namespace: testSourceNamespace, MetricName: "Usage", Dimensions: map[string]string{"Id": "a"},
		ComparisonOperator: "GreaterThanThreshold", Threshold: 1, Period: 60, EvaluationPeriods: 1, Stat: "Average",
	}))

	var wg sync.WaitGroup

	for i := range 16 {
		wg.Go(func() {
			src.set(usage("a", float64(i)))

			if err := m.PutMetricData(ctx, []driver.MetricDatum{{
				Namespace: testSourceNamespace, MetricName: "Usage", Value: 1, Dimensions: map[string]string{"Id": "a"},
			}}); err != nil {
				t.Errorf("PutMetricData: %v", err)
			}

			if _, err := m.ListMetricsDetailed(ctx); err != nil {
				t.Errorf("ListMetricsDetailed: %v", err)
			}

			if _, err := m.GetMetricData(ctx, driver.GetMetricInput{
				Namespace: testSourceNamespace, MetricName: "Usage", Dimensions: map[string]string{"Id": "a"},
				StartTime: now.Add(-time.Hour), EndTime: now.Add(time.Hour), Period: 60, Stat: "Sum",
			}); err != nil {
				t.Errorf("GetMetricData: %v", err)
			}

			m.Tick(ctx, now.Add(time.Duration(i)*time.Minute))
		})
	}

	wg.Wait()
}
