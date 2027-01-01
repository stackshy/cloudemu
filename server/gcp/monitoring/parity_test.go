package monitoring_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	monitoring "google.golang.org/api/monitoring/v3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	parent = "projects/p1"
	custom = "custom.googleapis.com/parity"
)

func wantCode(t *testing.T, err error, code int, contains string) {
	t.Helper()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != code || !strings.Contains(apiErr.Message, contains) {
		t.Fatalf("err = %v, want %d containing %q", err, code, contains)
	}
}

func rfc(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func intSeries(at time.Time, v int64, label string) *monitoring.TimeSeries {
	return &monitoring.TimeSeries{
		Metric:   &monitoring.Metric{Type: custom, Labels: map[string]string{"a": label}},
		Resource: &monitoring.MonitoredResource{Type: "generic_node", Labels: map[string]string{"node_id": "n-" + label}},
		Points: []*monitoring.Point{{
			Interval: &monitoring.TimeInterval{EndTime: rfc(at)},
			Value:    &monitoring.TypedValue{Int64Value: &v},
		}},
	}
}

func write(svc *monitoring.Service, s ...*monitoring.TimeSeries) error {
	_, err := svc.Projects.TimeSeries.Create(parent, &monitoring.CreateTimeSeriesRequest{TimeSeries: s}).Do()

	return err
}

func TestTimeSeriesWriteReadAndAggregate(t *testing.T) {
	svc := newScopedClient(t)
	now := time.Now().Truncate(time.Second)

	for i, at := range []time.Time{now.Add(-90 * time.Second), now.Add(-30 * time.Second)} {
		if err := write(svc, intSeries(at, int64(2+i*2), "x"), intSeries(at, 10, "y")); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}

	list := func() *monitoring.ProjectsTimeSeriesListCall {
		return svc.Projects.TimeSeries.List(parent).Filter(`metric.type="` + custom + `"`).
			IntervalStartTime(rfc(now.Add(-2 * time.Minute))).IntervalEndTime(rfc(now))
	}

	raw, err := list().Do()
	if err != nil || len(raw.TimeSeries) != 2 {
		t.Fatalf("list = %v, %v", raw, err)
	}

	first := raw.TimeSeries[0]
	if first.Resource.Type != "generic_node" || first.Resource.Labels["node_id"] != "n-x" || first.Metric.Labels["a"] != "x" ||
		first.ValueType != "INT64" || *first.Points[0].Value.Int64Value != 4 {
		t.Fatalf("series = %+v %+v", first, first.Resource)
	}

	paged, err := list().PageSize(3).Do()
	if err != nil || paged.NextPageToken == "" || len(paged.TimeSeries) != 2 || len(paged.TimeSeries[1].Points) != 1 {
		t.Fatalf("paged = %+v, %v", paged, err)
	}

	rest, err := list().PageSize(3).PageToken(paged.NextPageToken).Do()
	if err != nil || rest.NextPageToken != "" || len(rest.TimeSeries) != 1 {
		t.Fatalf("second page = %+v, %v", rest, err)
	}

	headers, err := list().View("HEADERS").Do()
	if err != nil || len(headers.TimeSeries) != 2 || headers.TimeSeries[0].Points != nil {
		t.Fatalf("headers = %+v, %v", headers, err)
	}

	sum, err := list().AggregationAlignmentPeriod("300s").AggregationPerSeriesAligner("ALIGN_MEAN").
		AggregationCrossSeriesReducer("REDUCE_SUM").Do()
	if err != nil || len(sum.TimeSeries) != 1 || *sum.TimeSeries[0].Points[0].Value.DoubleValue != 13 {
		t.Fatalf("reduced = %+v, %v", sum, err)
	}

	grouped, err := list().AggregationAlignmentPeriod("300s").AggregationPerSeriesAligner("ALIGN_MAX").
		AggregationCrossSeriesReducer("REDUCE_MAX").AggregationGroupByFields("metric.label.a").Do()
	if err != nil || len(grouped.TimeSeries) != 2 || *grouped.TimeSeries[0].Points[0].Value.Int64Value != 4 {
		t.Fatalf("grouped = %+v, %v", grouped, err)
	}

	_, err = list().AggregationAlignmentPeriod("300s").AggregationPerSeriesAligner("ALIGN_RATE").Do()
	wantCode(t, err, http.StatusBadRequest, "cannot be applied")

	_, err = list().AggregationCrossSeriesReducer("REDUCE_SUM").Do()
	wantCode(t, err, http.StatusBadRequest, "reducer needs an aligner")

	_, err = svc.Projects.TimeSeries.List(parent).IntervalEndTime(rfc(now)).Do()
	wantCode(t, err, http.StatusBadRequest, "filter")

	_, err = list().View("BOGUS").Do()
	if err == nil {
		t.Fatal("bogus view accepted")
	}
}

func TestTimeSeriesWriteRules(t *testing.T) {
	svc := newScopedClient(t)
	now := time.Now().Truncate(time.Second)

	if err := write(svc, intSeries(now.Add(-time.Minute), 1, "x")); err != nil {
		t.Fatalf("seed: %v", err)
	}

	d := 1.5
	double := intSeries(now, 1, "x")
	double.Points[0].Value = &monitoring.TypedValue{DoubleValue: &d}
	builtin := intSeries(now, 1, "x")
	builtin.Metric.Type = "compute.googleapis.com/instance/uptime"
	twoPoints := intSeries(now, 1, "x")
	twoPoints.Points = append(twoPoints.Points, twoPoints.Points[0])

	cases := []struct {
		name, msg string
		series    []*monitoring.TimeSeries
	}{
		{"value type", "must be INT64, but is DOUBLE", []*monitoring.TimeSeries{double}},
		{"older", "written in order", []*monitoring.TimeSeries{intSeries(now.Add(-2*time.Minute), 1, "x")}},
		{"too fast", "sampling period", []*monitoring.TimeSeries{intSeries(now.Add(-58*time.Second), 1, "x")}},
		{"too old", "25h", []*monitoring.TimeSeries{intSeries(now.Add(-26*time.Hour), 1, "z")}},
		{"built-in", "users can write", []*monitoring.TimeSeries{builtin}},
		{"two points", "exactly one point", []*monitoring.TimeSeries{twoPoints}},
		{"duplicate", "Duplicate", []*monitoring.TimeSeries{intSeries(now, 1, "d"), intSeries(now, 1, "d")}},
		{"limit", "at most 200", make([]*monitoring.TimeSeries, 201)},
	}

	for i := range cases[len(cases)-1].series {
		cases[len(cases)-1].series[i] = intSeries(now, 1, "n")
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantCode(t, write(svc, tc.series...), http.StatusBadRequest, tc.msg)
		})
	}

	desc, err := svc.Projects.MetricDescriptors.Get(parent + "/metricDescriptors/" + custom).Do()
	if err != nil || desc.ValueType != "INT64" || len(desc.Labels) != 1 || desc.Labels[0].Key != "a" {
		t.Fatalf("auto descriptor = %+v, %v", desc, err)
	}
}

func TestListPagination(t *testing.T) {
	svc := newScopedClient(t)

	for _, email := range []string{"a@x.io", "b@x.io", "c@x.io"} {
		newChannel(t, svc, email)
		if _, err := svc.Projects.AlertPolicies.Create("projects/p1", &monitoring.AlertPolicy{
			DisplayName: email, Combiner: "OR", Conditions: []*monitoring.Condition{testCondition()},
		}).Do(); err != nil {
			t.Fatalf("policy: %v", err)
		}
	}

	policies, err := svc.Projects.AlertPolicies.List(parent).PageSize(2).Do()
	if err != nil || len(policies.AlertPolicies) != 2 || policies.NextPageToken == "" || policies.TotalSize != 3 {
		t.Fatalf("policies = %+v, %v", policies, err)
	}

	channels, err := svc.Projects.NotificationChannels.List(parent).PageSize(2).Do()
	if err != nil || len(channels.NotificationChannels) != 2 || channels.NextPageToken == "" {
		t.Fatalf("channels = %+v, %v", channels, err)
	}

	filtered, err := svc.Projects.AlertPolicies.List(parent).Filter(`display_name="b@x.io"`).Do()
	if err != nil || len(filtered.AlertPolicies) != 1 {
		t.Fatalf("filtered = %+v, %v", filtered, err)
	}
}

func TestAlertPolicyAndChannelRules(t *testing.T) {
	svc := newScopedClient(t)

	_, err := svc.Projects.AlertPolicies.Create(parent, &monitoring.AlertPolicy{DisplayName: "empty"}).Do()
	wantCode(t, err, http.StatusBadRequest, "conditions")

	policy := &monitoring.AlertPolicy{
		DisplayName: "p", Combiner: "OR", Conditions: []*monitoring.Condition{testCondition()},
		NotificationChannels: []string{parent + "/notificationChannels/404"},
	}
	_, err = svc.Projects.AlertPolicies.Create(parent, policy).Do()
	wantCode(t, err, http.StatusNotFound, "does not exist")

	_, err = svc.Projects.NotificationChannels.Create(parent, &monitoring.NotificationChannel{Type: "email"}).Do()
	wantCode(t, err, http.StatusBadRequest, "email_address")

	channel := newChannel(t, svc, "a@x.io")
	policy.NotificationChannels = []string{channel}

	created, err := svc.Projects.AlertPolicies.Create(parent, policy).Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	_, err = svc.Projects.NotificationChannels.Delete(channel).Do()
	wantCode(t, err, http.StatusBadRequest, "referenced")

	if _, err = svc.Projects.NotificationChannels.Delete(channel).Force(true).Do(); err != nil {
		t.Fatalf("force delete: %v", err)
	}

	got, err := svc.Projects.AlertPolicies.Get(created.Name).Do()
	if err != nil || len(got.NotificationChannels) != 0 {
		t.Fatalf("policy still references the channel: %+v, %v", got, err)
	}
}

func TestDescriptorRules(t *testing.T) {
	svc := newScopedClient(t)

	_, err := svc.Projects.MetricDescriptors.Create(parent, &monitoring.MetricDescriptor{Type: custom}).Do()
	wantCode(t, err, http.StatusBadRequest, "metric kind")

	md := &monitoring.MetricDescriptor{Type: custom, MetricKind: "GAUGE", ValueType: "INT64"}
	if _, err = svc.Projects.MetricDescriptors.Create(parent, md).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	md.ValueType = "DOUBLE"
	_, err = svc.Projects.MetricDescriptors.Create(parent, md).Do()
	wantCode(t, err, http.StatusBadRequest, "cannot be changed")

	list, err := svc.Projects.MetricDescriptors.List(parent).Filter(`metric.type = starts_with("custom.")`).Do()
	if err != nil || len(list.MetricDescriptors) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	_, err = svc.Projects.MetricDescriptors.Delete(parent + "/metricDescriptors/compute.googleapis.com/instance/uptime").Do()
	wantCode(t, err, http.StatusBadRequest, "built-in")

	res, err := svc.Projects.MonitoredResourceDescriptors.Get(parent + "/monitoredResourceDescriptors/gce_instance").Do()
	if err != nil || len(res.Labels) != 3 {
		t.Fatalf("resource descriptor = %+v, %v", res, err)
	}
}

func TestUptimeGroupServiceSnooze(t *testing.T) {
	svc := newScopedClient(t)

	up := &monitoring.UptimeCheckConfig{
		DisplayName: "My Site", Timeout: "10s", HttpCheck: &monitoring.HttpCheck{Path: "h"},
		MonitoredResource: &monitoring.MonitoredResource{Type: "uptime_url"},
	}

	got, err := svc.Projects.UptimeCheckConfigs.Create(parent, up).Do()
	if err != nil || got.Period != "60s" || got.HttpCheck.Path != "/h" || got.HttpCheck.Port != 80 ||
		!strings.Contains(got.Name, "/my-site-") {
		t.Fatalf("uptime = %+v, %v", got, err)
	}

	up.Timeout = "61s"
	_, err = svc.Projects.UptimeCheckConfigs.Create(parent, up).Do()
	wantCode(t, err, http.StatusBadRequest, "timeout")

	patched, err := svc.Projects.UptimeCheckConfigs.Patch(got.Name, &monitoring.UptimeCheckConfig{Timeout: "5s"}).
		UpdateMask("timeout").Do()
	if err != nil || patched.Timeout != "5s" || patched.DisplayName != "My Site" {
		t.Fatalf("patch = %+v, %v", patched, err)
	}

	g, err := svc.Projects.Groups.Create(parent, &monitoring.Group{DisplayName: "g", Filter: "x"}).Do()
	if err != nil {
		t.Fatalf("group: %v", err)
	}

	if _, err = svc.Projects.Groups.Create(parent, &monitoring.Group{DisplayName: "c", Filter: "x", ParentName: g.Name}).Do(); err != nil {
		t.Fatalf("child: %v", err)
	}

	_, err = svc.Projects.Groups.Delete(g.Name).Do()
	wantCode(t, err, http.StatusBadRequest, "child groups")

	if _, err = svc.Projects.Groups.Delete(g.Name).Recursive(true).Do(); err != nil {
		t.Fatalf("recursive delete: %v", err)
	}

	serviceAndSnooze(t, svc)
}

func serviceAndSnooze(t *testing.T, svc *monitoring.Service) {
	t.Helper()

	s, err := svc.Services.Create(parent, &monitoring.MService{Custom: &monitoring.Custom{}}).ServiceId("s1").Do()
	if err != nil {
		t.Fatalf("service: %v", err)
	}

	slo := &monitoring.ServiceLevelObjective{
		Goal: 0.99, RollingPeriod: "2592000s",
		ServiceLevelIndicator: &monitoring.ServiceLevelIndicator{BasicSli: &monitoring.BasicSli{}},
	}
	if _, err = svc.Services.ServiceLevelObjectives.Create(s.Name, slo).ServiceLevelObjectiveId("o").Do(); err != nil {
		t.Fatalf("slo: %v", err)
	}

	slo.Goal = 1
	_, err = svc.Services.ServiceLevelObjectives.Create(s.Name, slo).Do()
	wantCode(t, err, http.StatusBadRequest, "goal")

	if _, err = svc.Services.Delete(s.Name).Do(); err != nil {
		t.Fatalf("service delete: %v", err)
	}

	_, err = svc.Services.ServiceLevelObjectives.Get(s.Name + "/serviceLevelObjectives/o").Do()
	wantCode(t, err, http.StatusNotFound, "does not exist")

	_, err = svc.Projects.Snoozes.Create(parent, &monitoring.Snooze{
		DisplayName: "z", Criteria: &monitoring.Criteria{Policies: []string{parent + "/alertPolicies/1"}},
	}).Do()
	wantCode(t, err, http.StatusNotFound, "does not exist")
}

// TestResourcesSurviveSnapshot checks that written state survives a restore.
func TestResourcesSurviveSnapshot(t *testing.T) {
	src := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	dst := cloudemu.NewGCP(config.WithGCPProjects("p1"))

	serve := func(h http.Handler) *monitoring.Service {
		ts := httptest.NewServer(h)
		t.Cleanup(ts.Close)

		return newClient(t, ts)
	}

	a := serve(gcpserver.New(gcpserver.Drivers{Monitoring: src.CloudMonitoring}))
	channel := newChannel(t, a, "a@x.io")

	if err := write(a, intSeries(time.Now(), 7, "x")); err != nil {
		t.Fatalf("write: %v", err)
	}

	state, err := snapshottest.Take(t.Context(), src.CloudMonitoring, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	if err := dst.CloudMonitoring.Restore(t.Context(), state); err != nil {
		t.Fatalf("restore: %v", err)
	}

	b := serve(gcpserver.New(gcpserver.Drivers{Monitoring: dst.CloudMonitoring}))
	if _, err := b.Projects.NotificationChannels.Get(channel).Do(); err != nil {
		t.Fatalf("channel lost: %v", err)
	}

	series, err := b.Projects.TimeSeries.List(parent).Filter(`metric.type="` + custom + `"`).
		IntervalStartTime(rfc(time.Now().Add(-time.Hour))).IntervalEndTime(rfc(time.Now().Add(time.Minute))).Do()
	if err != nil || len(series.TimeSeries) != 1 || series.TimeSeries[0].Resource.Type != "generic_node" {
		t.Fatalf("series lost: %+v, %v", series, err)
	}
}

// TestFilterOrAndParentheses checks the OR operator and parentheses, that OR
// binds tighter than AND, and that operators must be uppercase.
func TestFilterOrAndParentheses(t *testing.T) {
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	svc := newScopedClient(t, config.WithClock(clk))
	now := clk.Now()

	if err := write(svc, intSeries(now, 1, "a"), intSeries(now, 1, "b"), intSeries(now, 1, "c")); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"a", "b", "c"} {
		_, err := svc.Projects.AlertPolicies.Create(parent, &monitoring.AlertPolicy{
			DisplayName: name, Combiner: "OR", Conditions: []*monitoring.Condition{testCondition()},
		}).Do()
		if err != nil {
			t.Fatal(err)
		}
	}

	const metric = `metric.type="` + custom + `"`

	for filter, want := range map[string]string{
		metric + ` AND (metric.labels.a="a" OR metric.labels.a="b")`:                                "ab",
		metric + ` AND metric.labels.a="a" OR metric.labels.a="b"`:                                  "ab",
		metric + ` metric.labels.a="a" OR metric.labels.a="b"`:                                      "ab",
		metric + ` AND ((metric.labels.a="a") OR (metric.labels.a="b" AND resource.type="global"))`: "a",
		`(` + metric + `) AND metric.labels.a = one_of("b", "c")`:                                   "bc",
	} {
		got := ""
		for _, s := range listSeriesAt(t, svc, "p1", filter, now) {
			got += s.Metric.Labels["a"]
		}

		if got != want {
			t.Errorf("%s: series %q, want %q", filter, got, want)
		}
	}

	policies, err := svc.Projects.AlertPolicies.List(parent).Filter(`display_name="a" OR display_name="b"`).Do()
	if err != nil || len(policies.AlertPolicies) != 2 {
		t.Fatalf("policies = %+v, %v", policies, err)
	}

	for filter, contains := range map[string]string{
		metric + ` and metric.labels.a="a"`:                          "could not parse",
		metric + ` AND (metric.labels.a="a" or metric.labels.a="b")`: "could not parse",
		metric + ` AND (metric.labels.a="a"`:                         "could not parse",
		metric + ` AND metric.labels.a="a")`:                         "could not parse",
		metric + ` AND ()`:                                           "could not parse",
		metric + ` OR`:                                               "could not parse",
		strings.Repeat("(", 5000) + metric:                           "could not parse",
		metric + ` OR metric.labels.a="a"`:                           "must specify a metric type",
		metric + ` AND (metric.labels.a="a" OR bogus="b")`:           "unsupported field",
	} {
		_, err := svc.Projects.TimeSeries.List(parent).Filter(filter).IntervalEndTime(rfc(now)).Do()
		wantCode(t, err, http.StatusBadRequest, contains)
	}

	// A condition must restrict both types whichever alternative matches.
	cond := testCondition()
	cond.ConditionThreshold.Filter = metric + ` AND (resource.type="global" OR metric.labels.a="a")`
	_, err = svc.Projects.AlertPolicies.Create(parent, &monitoring.AlertPolicy{
		DisplayName: "p", Combiner: "OR", Conditions: []*monitoring.Condition{cond},
	}).Do()
	wantCode(t, err, http.StatusBadRequest, "resource.type")

	cond.ConditionThreshold.Filter = metric + ` AND (resource.type="global" OR resource.type="gce_instance")`
	created, err := svc.Projects.AlertPolicies.Create(parent, &monitoring.AlertPolicy{
		DisplayName: "p", Combiner: "OR", Conditions: []*monitoring.Condition{cond},
	}).Do()
	if err != nil {
		t.Fatalf("OR of resource types refused: %v", err)
	}

	read, err := svc.Projects.AlertPolicies.Get(created.Name).Do()
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range []*monitoring.AlertPolicy{created, read} {
		if got := p.Conditions[0].ConditionThreshold.Filter; got != cond.ConditionThreshold.Filter {
			t.Errorf("filter = %q, want %q", got, cond.ConditionThreshold.Filter)
		}
	}
}
