package redshift

import (
	"context"
	"strings"
	"testing"

	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestListEventCategories(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	all, err := m.ListEventCategories(ctx, "")
	requireNoError(t, err)

	names := make([]string, 0, len(all))
	for _, c := range all {
		names = append(names, c.SourceType)
	}

	assertEqual(t, "cluster cluster-parameter-group cluster-security-group cluster-snapshot scheduled-action", strings.Join(names, " "))

	one, err := m.ListEventCategories(ctx, "cluster-security-group")
	requireNoError(t, err)
	assertEqual(t, 1, len(one))
	assertEqual(t, 3, len(one[0].Events))
	assertEqual(t, "REDSHIFT-EVENT-4002", one[0].Events[0].EventID)
	assertEqual(t, "security", strings.Join(one[0].Events[0].EventCategories, " "))
	assertEqual(t, "INFO", one[0].Events[0].Severity)
	assertEqual(t, "Cluster security group [group name] was created.", one[0].Events[0].Description)

	none, err := m.ListEventCategories(ctx, "nope")
	requireNoError(t, err)
	assertEqual(t, 0, len(none))
}

// TestRecordedEventsMatchCatalog pins that every event cloudemu records is in
// the catalog and has the source type, category and severity listed there.
func TestRecordedEventsMatchCatalog(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	catalog, err := m.ListEventCategories(ctx, "")
	requireNoError(t, err)

	type listed struct{ sourceType, categories, severity string }

	want := map[string]listed{}

	for _, c := range catalog {
		for _, e := range c.Events {
			want[e.EventID] = listed{c.SourceType, strings.Join(e.EventCategories, " "), e.Severity}
		}
	}

	for id := range eventFormats {
		m.recordEvent(id, "src")
	}

	events, err := m.DescribeEvents(ctx, &rdbdriver.RedshiftEventsInput{})
	requireNoError(t, err)
	assertEqual(t, len(eventFormats), len(events))

	for i := range events {
		e := &events[i]
		assertEqual(t, want[e.EventID], listed{e.SourceType, strings.Join(e.EventCategories, " "), e.Severity})
	}
}
