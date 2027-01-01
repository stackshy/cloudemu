package monitoring

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func TestDisabledChannelGetsNoIncident(t *testing.T) {
	m, _ := newTestMock()
	ctx := context.Background()

	ch, err := m.GCPCreate(ctx, driver.GCPNotificationChannels, "projects/p", "", map[string]any{
		"type": "webhook_tokenauth", "labels": map[string]any{"url": "http://example.invalid"}, "enabled": false,
	})
	requireNoError(t, err)

	name := str(ch, fieldName)
	assertEqual(t, true, m.channelDisabled(name))

	_, err = m.GCPUpdate(ctx, driver.GCPNotificationChannels, name, map[string]any{"enabled": true}, []string{"enabled"})
	requireNoError(t, err)
	assertEqual(t, false, m.channelDisabled(name))

	_, err = m.GCPGet(ctx, driver.GCPNotificationChannels, "projects/other/notificationChannels/"+lastSegment(name))
	assertEqual(t, true, cerrors.IsNotFound(err))
}

func TestFilterLanguage(t *testing.T) {
	tests := []struct {
		filter, value string
		ok, match     bool
	}{
		{`metric.label.a="x"`, "x", true, true},
		{`metric.label.a != "x"`, "x", true, false},
		{`metric.label.a = starts_with("ab")`, "abc", true, true},
		{`metric.label.a = ends_with("bc")`, "abc", true, true},
		{`metric.label.a = has_substring("z")`, "abc", true, false},
		{`metric.label.a = one_of("q", "abc")`, "abc", true, true},
		{`metric.label.a :"b"`, "abc", true, true},
		{`metric.label.a = "unterminated`, "", false, false},
		{`metric.label.a >`, "", false, false},
	}

	for _, tc := range tests {
		filter, err := parseFilter(tc.filter)
		assertEqual(t, tc.ok, err == nil)

		if tc.ok {
			assertEqual(t, "metric.labels.a", filter.clauses()[0].key)
			assertEqual(t, tc.match, filter.matches(func(c *clause) bool { return c.matches(tc.value) }))
		}
	}
}

func TestExactTypes(t *testing.T) {
	tests := []struct {
		filter string
		want   string
	}{
		{`metric.type="custom.googleapis.com/a"`, "custom.googleapis.com/a"},
		{`(metric.type="custom.googleapis.com/a") AND metric.labels.x="1"`, "custom.googleapis.com/a"},
		{`metric.type="custom.googleapis.com/a" AND (metric.labels.x="1" OR metric.labels.x="2")`, "custom.googleapis.com/a"},
		{`metric.type="custom.googleapis.com/a" OR metric.type="custom.googleapis.com/b"`, ""},
		{`metric.type=one_of("custom.googleapis.com/a", "custom.googleapis.com/b")`, "custom.googleapis.com/a,custom.googleapis.com/b"},
	}

	for _, tc := range tests {
		filter, err := parseFilter(tc.filter)
		requireNoError(t, err)
		assertEqual(t, tc.want, strings.Join(exactTypes(filter), ","))
	}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, want, got any) {
	t.Helper()

	if want != got {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestSnoozeTimeRules checks that a snooze cannot start in the past and that
// its start and end decide which fields an update may change.
func TestSnoozeTimeRules(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	now := clk.Now()

	policy := func() string {
		p, err := m.GCPCreate(ctx, driver.GCPAlertPolicies, "projects/p", "", map[string]any{
			"displayName": "p", "conditions": []any{map[string]any{
				"displayName": "c", "conditionMatchedLog": map[string]any{"filter": "severity>=ERROR"},
			}},
		})
		requireNoError(t, err)

		return str(p, fieldName)
	}
	at := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
	first, second := policy(), policy()

	snooze := func(name, policy string, start, end time.Duration) map[string]any {
		return map[string]any{
			"displayName": name, "criteria": map[string]any{"policies": []any{policy}},
			"interval": map[string]any{"startTime": at(start), "endTime": at(end)},
		}
	}
	create := func(start, end time.Duration) (map[string]any, error) {
		return m.GCPCreate(ctx, driver.GCPSnoozes, "projects/p", "", snooze("s", first, start, end))
	}
	refused := func(what string, err error, is func(error) bool, contains string) {
		t.Helper()

		if !is(err) || !strings.Contains(err.Error(), contains) {
			t.Errorf("%s: err = %v, want one containing %q", what, err, contains)
		}
	}

	_, err := create(-2*time.Hour, time.Hour)
	refused("past start", err, cerrors.IsInvalidArgument, "start_time")

	// Requests may arrive up to 15 seconds after the start, and gcloud cancels a
	// future snooze by making it empty.
	_, err = create(-15*time.Second, time.Hour)
	requireNoError(t, err)
	_, err = create(time.Hour, time.Hour)
	requireNoError(t, err)

	created, err := create(time.Hour, 2*time.Hour)
	requireNoError(t, err)

	name := str(created, fieldName)
	update := func(doc map[string]any, mask ...string) (map[string]any, error) {
		return m.GCPUpdate(ctx, driver.GCPSnoozes, name, doc, mask)
	}

	// Before the start: the name and both times, not the criteria.
	_, err = update(snooze("s", second, time.Hour, 2*time.Hour), "criteria.policies")
	refused("criteria", err, cerrors.IsInvalidArgument, "criteria.policies")
	_, err = update(snooze("s", second, time.Hour, 2*time.Hour))
	refused("criteria without a mask", err, cerrors.IsInvalidArgument, "criteria")
	_, err = update(snooze("s", first, -time.Hour, 2*time.Hour), "interval.start_time")
	refused("start moved to the past", err, cerrors.IsInvalidArgument, "start_time")
	_, err = update(snooze("renamed", first, 30*time.Minute, 3*time.Hour), "displayName", "interval.start_time", "interval.endTime")
	requireNoError(t, err)

	// While active: the name and the end.
	clk.Advance(time.Hour)

	_, err = update(snooze("s", first, 90*time.Minute, 3*time.Hour), "interval.start_time")
	refused("start of an active snooze", err, cerrors.IsFailedPrecondition, "start_time")
	// gcloud cancels with a full snooze and no mask.
	got, err := update(snooze("renamed", first, 30*time.Minute, 61*time.Minute))
	requireNoError(t, err)
	assertEqual(t, at(61*time.Minute), str(obj(got, "interval"), "endTime"))

	// After the end: nothing.
	clk.Advance(time.Hour)

	_, err = update(snooze("edited", first, 30*time.Minute, 61*time.Minute), "display_name")
	refused("expired", err, cerrors.IsFailedPrecondition, "ended")

	// Exact start and end boundaries match snoozed's [start, end) interval.
	base := clk.Now()
	bAt := func(d time.Duration) string { return base.Add(d).UTC().Format(time.RFC3339) }
	bDoc := func(display string, start, end time.Duration) map[string]any {
		return map[string]any{
			"displayName": display, "criteria": map[string]any{"policies": []any{first}},
			"interval": map[string]any{"startTime": bAt(start), "endTime": bAt(end)},
		}
	}

	boundary, err := m.GCPCreate(ctx, driver.GCPSnoozes, "projects/p", "", bDoc("s", time.Hour, 2*time.Hour))
	requireNoError(t, err)

	bName := str(boundary, fieldName)

	clk.Advance(time.Hour) // now == start
	_, err = m.GCPUpdate(ctx, driver.GCPSnoozes, bName, bDoc("s", 90*time.Minute, 2*time.Hour), []string{"interval.start_time"})
	refused("start moved at exact start", err, cerrors.IsFailedPrecondition, "start_time")
	_, err = m.GCPUpdate(ctx, driver.GCPSnoozes, bName, bDoc("renamed-at-start", time.Hour, 2*time.Hour), []string{"display_name"})
	requireNoError(t, err)

	clk.Advance(time.Hour) // now == end
	_, err = m.GCPUpdate(ctx, driver.GCPSnoozes, bName, bDoc("extended-at-end", time.Hour, 3*time.Hour), []string{"interval.end_time"})
	refused("extended at exact end", err, cerrors.IsFailedPrecondition, "ended")

	// gcloud cancels an active snooze by sending its start back cut to
	// milliseconds, with a new end and no mask.
	fine := clk.Now().Add(time.Hour + 123456789*time.Nanosecond)
	cancel := func(start time.Time) map[string]any {
		return map[string]any{
			"displayName": "s", "criteria": map[string]any{"policies": []any{first}},
			"interval": map[string]any{
				"startTime": start.Format(time.RFC3339Nano), "endTime": clk.Now().Format(time.RFC3339Nano),
			},
		}
	}

	doc := cancel(fine)
	obj(doc, "interval")["endTime"] = fine.Add(time.Hour).Format(time.RFC3339Nano)
	precise, err := m.GCPCreate(ctx, driver.GCPSnoozes, "projects/p", "", doc)
	requireNoError(t, err)
	clk.Advance(90 * time.Minute)

	_, err = m.GCPUpdate(ctx, driver.GCPSnoozes, str(precise, fieldName), cancel(fine.Truncate(time.Millisecond).Add(time.Millisecond)), nil)
	refused("start moved by a millisecond", err, cerrors.IsFailedPrecondition, "start_time")
	_, err = m.GCPUpdate(ctx, driver.GCPSnoozes, str(precise, fieldName), cancel(fine.Truncate(time.Millisecond)), nil)
	requireNoError(t, err)
}

// Creating an existing descriptor again keeps its labels, and the label limit
// counts them; a refused create changes nothing.
func TestDescriptorRecreateKeepsLabelsInProvider(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	create := func(keys ...string) (map[string]any, error) {
		labels := make([]any, len(keys))
		for i, k := range keys {
			labels[i] = map[string]any{"key": k}
		}

		return m.GCPCreate(ctx, driver.GCPMetricDescriptors, "projects/p", "", map[string]any{
			"type": "custom.googleapis.com/m", "metricKind": "GAUGE", "valueType": "INT64", "labels": labels,
		})
	}
	keys := func(doc map[string]any) string {
		var out []string

		for _, l := range list(doc, "labels") {
			label, _ := l.(map[string]any)
			out = append(out, str(label, "key"))
		}

		return strings.Join(out, ",")
	}

	_, err := create("a", "b")
	requireNoError(t, err)

	got, err := create("c")
	requireNoError(t, err)
	assertEqual(t, "a,b,c", keys(got))

	more := make([]string, 28)
	for i := range more {
		more[i] = "k" + strconv.Itoa(i)
	}

	if _, err = create(more...); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("31 merged labels: err = %v", err)
	}

	got, err = m.GCPGet(ctx, driver.GCPMetricDescriptors, "projects/p/metricDescriptors/custom.googleapis.com/m")
	requireNoError(t, err)
	assertEqual(t, "a,b,c", keys(got))
}

// A reduction across series keeps the alignment window of DELTA points.
func TestReducedDeltaKeepsItsIntervalInProvider(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	end := clk.Now()

	for _, label := range []string{"x", "y"} {
		for i := range 3 {
			v := int64(10 * (i + 1))
			requireNoError(t, m.GCPWriteTimeSeries(ctx, "test-project", []driver.GCPTimeSeries{{
				MetricType: "custom.googleapis.com/m", MetricLabels: map[string]string{"a": label},
				ResourceType: "global", MetricKind: "CUMULATIVE",
				Points: []driver.GCPPoint{{
					StartTime: end.Add(-time.Hour), EndTime: end.Add(time.Duration(i-2) * time.Minute),
					Value: driver.GCPValue{Int64: &v},
				}},
			}}))
		}
	}

	got, err := m.GCPListTimeSeries(ctx, &driver.GCPTimeSeriesQuery{
		Project: "test-project", Filter: `metric.type="custom.googleapis.com/m"`,
		StartTime: end.Add(-2 * time.Minute), EndTime: end,
		Aggregation: &driver.GCPAggregation{
			AlignmentPeriod: time.Minute, PerSeriesAligner: "ALIGN_DELTA", CrossSeriesReducer: "REDUCE_SUM",
		},
	})
	requireNoError(t, err)

	if len(got) != 1 || got[0].MetricKind != "DELTA" || len(got[0].Points) == 0 {
		t.Fatalf("series = %+v", got)
	}

	for i, pt := range got[0].Points {
		wantEnd := end.Add(-time.Duration(i) * time.Minute)
		if !pt.EndTime.Equal(wantEnd) || !pt.StartTime.Equal(wantEnd.Add(-time.Minute)) {
			t.Errorf("point %d: [%v, %v], want one minute ending at %v", i, pt.StartTime, pt.EndTime, wantEnd)
		}
	}
}
