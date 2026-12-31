package monitoring_test

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	monitoring "google.golang.org/api/monitoring/v3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func listSeries(t *testing.T, svc *monitoring.Service, project, filter string) []*monitoring.TimeSeries {
	t.Helper()

	return listSeriesAt(t, svc, project, filter, time.Now())
}

func listSeriesAt(t *testing.T, svc *monitoring.Service, project, filter string, now time.Time) []*monitoring.TimeSeries {
	t.Helper()

	out, err := svc.Projects.TimeSeries.List("projects/" + project).Filter(filter).
		IntervalStartTime(rfc(now.Add(-time.Hour))).IntervalEndTime(rfc(now.Add(time.Hour))).Do()
	if err != nil {
		t.Fatalf("list %s: %v", filter, err)
	}

	return out.TimeSeries
}

func TestEmittedMetricsHaveTheirMonitoredResource(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Monitoring: cloudP.CloudMonitoring}))
	t.Cleanup(ts.Close)

	svc := newClient(t, ts)

	if err := cloudP.GCS.CreateBucket(ctx, "bkt1"); err != nil {
		t.Fatal(err)
	}

	if err := cloudP.GCS.PutObject(ctx, "bkt1", "k", []byte("x"), "text/plain", nil); err != nil {
		t.Fatal(err)
	}

	got := listSeries(t, svc, "mock-project", `metric.type="storage.googleapis.com/api/request_count" AND `+
		`resource.type="gcs_bucket" AND resource.labels.bucket_name="bkt1"`)
	if len(got) != 1 || got[0].Resource.Labels["location"] == "" || got[0].Resource.Labels["project_id"] != "mock-project" {
		t.Fatalf("gcs series = %+v", got)
	}

	tests := []struct {
		metric string
		dims   map[string]string
		typ    string
		labels map[string]string
	}{
		{"pubsub.googleapis.com/topic/send_message_operation_count", map[string]string{"topic_id": "t1"},
			"pubsub_topic", map[string]string{"topic_id": "t1"}},
		{"pubsub.googleapis.com/subscription/pull_message_operation_count", map[string]string{"subscription_id": "s1"},
			"pubsub_subscription", map[string]string{"subscription_id": "s1"}},
		{"cloudsql.googleapis.com/database/cpu/utilization", map[string]string{"database_id": "p:db"},
			"cloudsql_database", map[string]string{"database_id": "p:db"}},
		{"cloudfunctions.googleapis.com/function/execution_count", map[string]string{"function_name": "f"},
			"cloud_function", map[string]string{"function_name": "f"}},
		{"container.googleapis.com/container/cpu/usage_time", map[string]string{"cluster_name": "c"},
			"k8s_container", map[string]string{"cluster_name": "c"}},
		{"container.googleapis.com/node/count", map[string]string{"cluster_name": "c"},
			"k8s_node", map[string]string{"cluster_name": "c"}},
		{"redis.googleapis.com/stats/connected_clients", map[string]string{"instance_id": "r1"},
			"redis_instance", map[string]string{"instance_id": "r1"}},
		{"alloydb.googleapis.com/instance/cpu/utilization", map[string]string{
			"instance_id": "i", "resource_id": "projects/p/locations/l1/clusters/cl/instances/i",
		}, "alloydb.googleapis.com/Instance", map[string]string{"instance_id": "i", "cluster_id": "cl", "location": "l1"}},
		{"artifactregistry.googleapis.com/repository/request_count", map[string]string{"repository_name": "repo"},
			"artifactregistry.googleapis.com/Repository", map[string]string{"repository_id": "repo"}},
		{"aiplatform.googleapis.com/prediction/online/prediction_count", map[string]string{"endpoint": "e1"},
			"aiplatform.googleapis.com/Endpoint", map[string]string{"endpoint_id": "e1"}},
		{"firestore.googleapis.com/document/read_count", map[string]string{"collection_id": "col"},
			"firestore_instance", map[string]string{"project_id": "mock-project"}},
		{"compute.googleapis.com/instance/cpu/utilization", map[string]string{"instance_id": "77", "zone": "z1"},
			"gce_instance", map[string]string{"instance_id": "77", "zone": "z1"}},
	}

	for _, tc := range tests {
		ns, name, _ := strings.Cut(tc.metric, "/")

		err := cloudP.CloudMonitoring.PutMetricData(ctx, []mondriver.MetricDatum{
			{Namespace: ns, MetricName: name, Value: 1, Timestamp: time.Now(), Dimensions: tc.dims},
		})
		if err != nil {
			t.Fatal(err)
		}

		filter := `metric.type="` + tc.metric + `" AND resource.type="` + tc.typ + `"`
		for k, v := range tc.labels {
			filter += ` AND resource.labels.` + k + `="` + v + `"`
		}

		if got := listSeries(t, svc, "mock-project", filter); len(got) != 1 {
			t.Errorf("%s: %d series for %s", tc.metric, len(got), filter)
		}
	}
}

func TestGroupCyclesRejected(t *testing.T) {
	svc := newScopedClient(t)

	a, err := svc.Projects.Groups.Create(parent, &monitoring.Group{DisplayName: "a", Filter: `resource.type="gce_instance"`}).Do()
	if err != nil {
		t.Fatal(err)
	}

	child := func(name, p string) *monitoring.Group {
		g, createErr := svc.Projects.Groups.Create(parent,
			&monitoring.Group{DisplayName: name, ParentName: p, Filter: a.Filter}).Do()
		if createErr != nil {
			t.Fatal(createErr)
		}

		return g
	}
	b := child("b", a.Name)
	c := child("c", b.Name)

	for _, p := range []string{a.Name, b.Name, c.Name} {
		_, err = svc.Projects.Groups.Update(a.Name, &monitoring.Group{DisplayName: "a", ParentName: p, Filter: a.Filter}).Do()
		wantCode(t, err, http.StatusBadRequest, "own ancestor")
	}

	names := func(call *monitoring.ProjectsGroupsListCall) []string {
		out, listErr := call.Do()
		if listErr != nil {
			t.Fatal(listErr)
		}

		var n []string
		for _, g := range out.Group {
			n = append(n, g.DisplayName)
		}

		slices.Sort(n)

		return n
	}

	for want, call := range map[string]*monitoring.ProjectsGroupsListCall{
		"b":  svc.Projects.Groups.List(parent).ChildrenOfGroup(a.Name),
		"ab": svc.Projects.Groups.List(parent).AncestorsOfGroup(c.Name),
		"bc": svc.Projects.Groups.List(parent).DescendantsOfGroup(a.Name),
	} {
		got := ""
		for _, n := range names(call) {
			got += n
		}

		if got != want {
			t.Errorf("hierarchy list = %q, want %q", got, want)
		}
	}

	if _, err = svc.Projects.Groups.Delete(a.Name).Recursive(true).Do(); err != nil {
		t.Fatal(err)
	}

	if left := names(svc.Projects.Groups.List(parent)); len(left) != 0 {
		t.Fatalf("left = %v", left)
	}
}

func aligned(
	t *testing.T, svc *monitoring.Service, metric, aligner string, end time.Time, window time.Duration,
) []*monitoring.Point {
	t.Helper()

	out, err := svc.Projects.TimeSeries.List(parent).Filter(`metric.type="` + metric + `"`).
		IntervalStartTime(rfc(end.Add(-window))).IntervalEndTime(rfc(end)).
		AggregationAlignmentPeriod("60s").AggregationPerSeriesAligner(aligner).Do()
	if err != nil {
		t.Fatalf("%s: %v", aligner, err)
	}

	if len(out.TimeSeries) != 1 {
		t.Fatalf("%s: %d series", aligner, len(out.TimeSeries))
	}

	return out.TimeSeries[0].Points
}

func TestDeltaAndRateOfCumulativeCounter(t *testing.T) {
	svc := newScopedClient(t)
	end := time.Now().Truncate(time.Second)
	start := end.Add(-10 * time.Minute)
	reset := end.Add(-90 * time.Second)

	// 100, 160, 220, 280, then a reset counter at 30 and 90.
	values := []int64{100, 160, 220, 280, 30, 90}

	for i, v := range values {
		at := end.Add(time.Duration(i-len(values)+1) * time.Minute)
		s := intSeries(at, v, "x")
		s.MetricKind = "CUMULATIVE"
		s.Points[0].Interval.StartTime = rfc(start)

		if i >= 4 {
			s.Points[0].Interval.StartTime = rfc(reset.Add(-time.Minute))
		}

		if err := write(svc, s); err != nil {
			t.Fatal(err)
		}
	}

	// Newest first. The interval starts after the first point, which is still
	// the baseline of the second.
	want := []float64{60, 30, 60, 60, 60}

	delta := aligned(t, svc, custom, "ALIGN_DELTA", end, 4*time.Minute)
	rate := aligned(t, svc, custom, "ALIGN_RATE", end, 4*time.Minute)

	if len(delta) != len(want) || len(rate) != len(want) {
		t.Fatalf("delta %d points, rate %d points", len(delta), len(rate))
	}

	for i, w := range want {
		if *delta[i].Value.Int64Value != int64(w) || math.Abs(*rate[i].Value.DoubleValue-w/60) > 1e-9 {
			t.Errorf("point %d: delta %d rate %v, want %v", i, *delta[i].Value.Int64Value, *rate[i].Value.DoubleValue, w)
		}
	}
}

func TestDistributionAlignersAndRegexFilter(t *testing.T) {
	svc := newScopedClient(t)
	end := time.Now().Truncate(time.Second)
	metric := "custom.googleapis.com/latency"

	for i, counts := range [][]int64{{0, 10, 0}, {0, 0, 10}} {
		at := end.Add(time.Duration(i-1)*time.Minute - time.Second)
		s := &monitoring.TimeSeries{
			Metric:     &monitoring.Metric{Type: metric, Labels: map[string]string{"zone": "us-east1"}},
			Resource:   &monitoring.MonitoredResource{Type: "global"},
			MetricKind: "GAUGE",
			Points: []*monitoring.Point{{
				Interval: &monitoring.TimeInterval{EndTime: rfc(at)},
				Value: &monitoring.TypedValue{DistributionValue: &monitoring.Distribution{
					Count: 10, Mean: float64(5 + 10*i), BucketCounts: counts,
					BucketOptions: &monitoring.BucketOptions{ExplicitBuckets: &monitoring.Explicit{Bounds: []float64{0, 10, 20}}},
				}},
			}},
		}

		if err := write(svc, s); err != nil {
			t.Fatal(err)
		}
	}

	if p := aligned(t, svc, metric, "ALIGN_PERCENTILE_50", end, 2*time.Minute); *p[0].Value.DoubleValue != 15 {
		t.Errorf("p50 = %v", *p[0].Value.DoubleValue)
	}

	if p := aligned(t, svc, metric, "ALIGN_SUM", end, 2*time.Minute); len(p) != 2 || p[0].Value.DistributionValue.Count != 10 {
		t.Errorf("sum = %+v", p)
	}

	cumulative := metric + "/total"
	origin := end.Add(-time.Hour)

	for i, counts := range [][]int64{{0, 10, 0}, {0, 10, 4}} {
		at := end.Add(time.Duration(i-1)*time.Minute - time.Second)
		s := &monitoring.TimeSeries{
			Metric:     &monitoring.Metric{Type: cumulative},
			Resource:   &monitoring.MonitoredResource{Type: "global"},
			MetricKind: "CUMULATIVE",
			Points: []*monitoring.Point{{
				Interval: &monitoring.TimeInterval{StartTime: rfc(origin), EndTime: rfc(at)},
				Value: &monitoring.TypedValue{DistributionValue: &monitoring.Distribution{
					Count: 10 + int64(i)*4, Mean: 5 + float64(i)*2, BucketCounts: counts,
					BucketOptions: &monitoring.BucketOptions{ExplicitBuckets: &monitoring.Explicit{Bounds: []float64{0, 10, 20}}},
				}},
			}},
		}

		if err := write(svc, s); err != nil {
			t.Fatal(err)
		}
	}

	p := aligned(t, svc, cumulative, "ALIGN_DELTA", end, 2*time.Minute)
	if len(p) != 1 || p[0].Value.DistributionValue.Count != 4 || math.Abs(p[0].Value.DistributionValue.Mean-12) > 1e-9 {
		t.Errorf("distribution delta = %+v", p)
	}

	for filter, n := range map[string]int{
		`metric.labels.zone=monitoring.regex.full_match("us-.*")`: 1,
		`metric.labels.zone=monitoring.regex.full_match("us")`:    0,
		`metric.labels.zone=has_substring("east")`:                1,
		`metric.labels.zone=one_of("us-east1", "x")`:              1,
		`metric.labels.zone!=starts_with("us")`:                   0,
		`metric.labels.zone=ends_with("1")`:                       1,
	} {
		if got := listSeries(t, svc, "p1", `metric.type="`+metric+`" AND `+filter); len(got) != n {
			t.Errorf("%s: %d series, want %d", filter, len(got), n)
		}
	}

	for _, bad := range []string{`upper("US")`, `'us-east1'`, `one_of('us-east1')`, `monitoring.regex.full_match("(")`} {
		_, err := svc.Projects.TimeSeries.List(parent).
			Filter(`metric.type="` + metric + `" AND metric.labels.zone=` + bad).IntervalEndTime(rfc(end)).Do()
		wantCode(t, err, http.StatusBadRequest, "could not parse")
	}

	s := intSeries(end, 1, "x")
	s.Resource.Labels["project_id"] = "other"
	wantCode(t, write(svc, s), http.StatusBadRequest, "does not match")
}

// Writing 200 series on top of a long history must not rescan it per series.
func TestManySeriesOnLongHistory(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Monitoring: cloudP.CloudMonitoring}))
	t.Cleanup(ts.Close)

	svc := newClient(t, ts)
	history := make([]mondriver.MetricDatum, 10000)
	base := time.Now().Add(-5 * time.Hour)

	for i := range history {
		history[i] = mondriver.MetricDatum{
			Namespace: "custom.googleapis.com", MetricName: "parity", Value: 1, Timestamp: base.Add(time.Duration(i) * time.Second),
		}
	}

	if err := cloudP.CloudMonitoring.PutMetricData(ctx, history); err != nil {
		t.Fatal(err)
	}

	batch := make([]*monitoring.TimeSeries, 200)
	for i := range batch {
		batch[i] = intSeries(time.Now(), 1, time.Duration(i).String())
	}

	began := time.Now()

	if err := write(svc, batch...); err != nil {
		t.Fatal(err)
	}

	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("200 series took %v", took)
	}
}

func TestDistributionBucketLimits(t *testing.T) {
	svc := newScopedClient(t)
	linear := func(n int64) *monitoring.BucketOptions {
		return &monitoring.BucketOptions{LinearBuckets: &monitoring.Linear{NumFiniteBuckets: n, Width: 1}}
	}
	exponential := func(n int64, growth float64) *monitoring.BucketOptions {
		return &monitoring.BucketOptions{ExponentialBuckets: &monitoring.Exponential{
			NumFiniteBuckets: n, GrowthFactor: growth, Scale: 1,
		}}
	}
	explicit := func(n int) *monitoring.BucketOptions {
		bounds := make([]float64, n)
		for i := range bounds {
			bounds[i] = float64(i)
		}

		return &monitoring.BucketOptions{ExplicitBuckets: &monitoring.Explicit{Bounds: bounds}}
	}

	tests := []struct {
		name   string
		opts   *monitoring.BucketOptions
		count  int64
		counts []int64
		want   string
	}{
		{"linear max", linear(198), 1, []int64{1}, ""},
		{"explicit max", explicit(199), 1, []int64{1}, ""},
		{"linear over", linear(2_000_000_000), 1, []int64{1}, "numFiniteBuckets"},
		{"exponential over", exponential(199, 2), 1, []int64{1}, "numFiniteBuckets"},
		{"explicit over", explicit(200), 1, []int64{1}, "bounds"},
		{"overflowing bounds", exponential(198, 1e10), 1, []int64{1}, "finite"},
		{"too many counts", linear(1), 4, []int64{1, 1, 1, 1}, "bucketCounts for"},
		{"sum mismatch", linear(1), 5, []int64{1}, "sum of bucketCounts"},
		{"counts without options", nil, 1, []int64{1}, "bucketCounts for"},
	}

	for i, tc := range tests {
		s := &monitoring.TimeSeries{
			Metric:   &monitoring.Metric{Type: "custom.googleapis.com/h" + strconv.Itoa(i)},
			Resource: &monitoring.MonitoredResource{Type: "global"},
			Points: []*monitoring.Point{{
				Interval: &monitoring.TimeInterval{EndTime: rfc(time.Now())},
				Value: &monitoring.TypedValue{DistributionValue: &monitoring.Distribution{
					Count: tc.count, BucketOptions: tc.opts, BucketCounts: tc.counts,
				}},
			}},
		}

		err := write(svc, s)

		switch {
		case tc.want != "":
			wantCode(t, err, http.StatusBadRequest, tc.want)
		case err != nil:
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// TestReducedDeltaKeepsItsInterval checks that a cross-series reduction keeps
// the alignment window of DELTA points, also after a secondary aggregation, and
// leaves GAUGE points at a single instant.
func TestReducedDeltaKeepsItsInterval(t *testing.T) {
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	svc := newScopedClient(t, config.WithClock(clk))
	end := clk.Now().Truncate(time.Second)

	for i := range 4 {
		for _, label := range []string{"x", "y"} {
			s := intSeries(end.Add(time.Duration(i-3)*time.Minute), int64(10*(i+1)), label)
			s.MetricKind = "CUMULATIVE"
			s.Points[0].Interval.StartTime = rfc(end.Add(-time.Hour))

			if err := write(svc, s); err != nil {
				t.Fatal(err)
			}
		}
	}

	list := func(aligner string) *monitoring.ProjectsTimeSeriesListCall {
		return svc.Projects.TimeSeries.List(parent).Filter(`metric.type="` + custom + `"`).
			IntervalStartTime(rfc(end.Add(-2 * time.Minute))).IntervalEndTime(rfc(end)).
			AggregationAlignmentPeriod("60s").AggregationPerSeriesAligner(aligner).AggregationCrossSeriesReducer("REDUCE_SUM")
	}
	secondary := list("ALIGN_DELTA").SecondaryAggregationAlignmentPeriod("60s").
		SecondaryAggregationPerSeriesAligner("ALIGN_SUM").SecondaryAggregationCrossSeriesReducer("REDUCE_MAX")

	tests := []struct {
		name, kind string
		call       *monitoring.ProjectsTimeSeriesListCall
		width      time.Duration
	}{
		{"delta", "DELTA", list("ALIGN_DELTA"), time.Minute},
		{"secondary", "DELTA", secondary, time.Minute},
		{"gauge", "GAUGE", list("ALIGN_RATE"), 0},
	}

	for _, tc := range tests {
		out, err := tc.call.Do()
		if err != nil || len(out.TimeSeries) != 1 || out.TimeSeries[0].MetricKind != tc.kind || len(out.TimeSeries[0].Points) != 3 {
			t.Fatalf("%s: series = %+v, %v", tc.name, out, err)
		}

		for i, p := range out.TimeSeries[0].Points {
			wantEnd := end.Add(-time.Duration(i) * time.Minute)
			if p.Interval.EndTime != rfc(wantEnd) || p.Interval.StartTime != rfc(wantEnd.Add(-tc.width)) {
				t.Errorf("%s point %d: interval %+v, want %v ending at %v", tc.name, i, p.Interval, tc.width, wantEnd)
			}
		}
	}
}

// Two stored series that are one series of the API hold points with the same
// end time; a page cut between them loses none.
func TestPagePointsWithOneEndTime(t *testing.T) {
	cloudP := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Monitoring: cloudP.CloudMonitoring}))
	t.Cleanup(ts.Close)

	svc := newClient(t, ts)
	end := time.Now().Truncate(time.Second)
	datum := func(value float64, at time.Time, dims map[string]string) mondriver.MetricDatum {
		return mondriver.MetricDatum{
			Namespace: "custom.googleapis.com", MetricName: "twice", Value: value, Timestamp: at, Dimensions: dims,
		}
	}

	if err := cloudP.CloudMonitoring.PutMetricData(t.Context(), []mondriver.MetricDatum{
		datum(1, end.Add(-time.Minute), map[string]string{"a": "1"}),
		datum(2, end, map[string]string{"a": "1"}),
		datum(3, end, map[string]string{"a": "1", "project_id": "mock-project"}),
	}); err != nil {
		t.Fatal(err)
	}

	list := func(size int64) (points int) {
		call := svc.Projects.TimeSeries.List("projects/mock-project").Filter(`metric.type="custom.googleapis.com/twice"`).
			IntervalStartTime(rfc(end.Add(-time.Hour))).IntervalEndTime(rfc(end)).PageSize(size)

		if err := call.Pages(t.Context(), func(page *monitoring.ListTimeSeriesResponse) error {
			for _, s := range page.TimeSeries {
				points += len(s.Points)
			}

			return nil
		}); err != nil {
			t.Fatal(err)
		}

		return points
	}

	if all, paged := list(100), list(1); all != 3 || paged != all {
		t.Fatalf("%d points in one page, %d in pages of one, want 3", all, paged)
	}
}

// gcloud cancels an active snooze by sending its start back cut to
// milliseconds, with a new end and no update mask.
func TestSnoozeCancelWithMillisecondStart(t *testing.T) {
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	svc := newScopedClient(t, config.WithClock(clk))

	policy, err := svc.Projects.AlertPolicies.Create(parent, &monitoring.AlertPolicy{
		DisplayName: "p", Combiner: "OR", Conditions: []*monitoring.Condition{testCondition()},
	}).Do()
	if err != nil {
		t.Fatal(err)
	}

	start := clk.Now().Add(123456 * time.Microsecond)
	snooze := &monitoring.Snooze{
		DisplayName: "s", Criteria: &monitoring.Criteria{Policies: []string{policy.Name}},
		Interval: &monitoring.TimeInterval{StartTime: rfc(start), EndTime: rfc(start.Add(time.Hour))},
	}

	created, err := svc.Projects.Snoozes.Create(parent, snooze).Do()
	if err != nil {
		t.Fatal(err)
	}

	clk.Advance(time.Minute)

	snooze.Interval = &monitoring.TimeInterval{StartTime: rfc(start.Truncate(time.Millisecond)), EndTime: rfc(clk.Now())}

	got, err := svc.Projects.Snoozes.Patch(created.Name, snooze).Do()
	if err != nil || got.Interval.EndTime != rfc(clk.Now()) {
		t.Fatalf("cancel = %+v, %v", got, err)
	}
}

// A policy restored from an older snapshot, with a lowercase "and" and Go
// durations, can have another field patched.
func TestPatchRestoredLegacyPolicy(t *testing.T) {
	src := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	dst := cloudemu.NewGCP(config.WithGCPProjects("p1"))

	serve := func(h http.Handler) *monitoring.Service {
		ts := httptest.NewServer(h)
		t.Cleanup(ts.Close)

		return newClient(t, ts)
	}

	cond := testCondition()
	cond.ConditionThreshold.Filter = `metric.type="` + custom + `" AND resource.type="global"`
	cond.ConditionThreshold.Duration = "60s"

	created, err := serve(gcpserver.New(gcpserver.Drivers{Monitoring: src.CloudMonitoring})).
		Projects.AlertPolicies.Create(parent, &monitoring.AlertPolicy{
		DisplayName: "p", Combiner: "OR", Conditions: []*monitoring.Condition{cond},
	}).Do()
	if err != nil {
		t.Fatal(err)
	}

	state, err := snapshottest.Take(t.Context(), src.CloudMonitoring, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	legacy := strings.NewReplacer(` AND `, ` and `, `"duration":"60s"`, `"duration":"1m"`).Replace(string(state.State))
	state.State = []byte(legacy)

	if err := dst.CloudMonitoring.Restore(t.Context(), state); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := serve(gcpserver.New(gcpserver.Drivers{Monitoring: dst.CloudMonitoring})).
		Projects.AlertPolicies.Patch(created.Name, &monitoring.AlertPolicy{DisplayName: "renamed"}).
		UpdateMask("displayName").Do()
	if err != nil || got.DisplayName != "renamed" || got.Conditions[0].ConditionThreshold.Duration != "1m" {
		t.Fatalf("patch = %+v, %v", got, err)
	}
}
