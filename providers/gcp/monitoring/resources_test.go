package monitoring

import (
	"context"
	"testing"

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
		clauses, err := parseFilter(tc.filter)
		assertEqual(t, tc.ok, err == nil)

		if tc.ok {
			assertEqual(t, "metric.labels.a", clauses[0].key)
			assertEqual(t, tc.match, clauses[0].matches(tc.value))
		}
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
