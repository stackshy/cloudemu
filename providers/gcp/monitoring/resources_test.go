package monitoring

import (
	"context"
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
}
