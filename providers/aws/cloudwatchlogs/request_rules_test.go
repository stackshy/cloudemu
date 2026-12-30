package cloudwatchlogs

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

func TestRequestRules(t *testing.T) {
	m, ctx := newTestMock(), context.Background()

	size := func(member, limit string) string {
		return "1 validation error detected: Value at '" + member + "' failed to satisfy constraint: Member must have value between 1 and " + limit
	}
	null := func(member string) string {
		return "1 validation error detected: Value null at '" + member + "' failed to satisfy constraint: Member must not be null"
	}
	export := func(from, to time.Time) func() error {
		return func() error {
			_, err := m.CreateExportTask(ctx, &driver.CreateExportTaskInput{LogGroupName: "g", Destination: "b", From: from, To: to})

			return err
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "log groups", Message: size("limit", "1000"), Call: func() error {
			_, err := m.ListAWSLogGroups(ctx, driver.ListLogGroupsFilter{PageSize: 1001})

			return err
		}},
		{Name: "metric filters", Message: size("limit", "50"), Call: func() error {
			_, err := m.DescribeAWSMetricFilters(ctx, driver.DescribeMetricFiltersInput{PageSize: -1})

			return err
		}},
		{Name: "queries", Message: size("maxResults", "1000"), Call: func() error {
			_, err := m.DescribeQueries(ctx, driver.DescribeQueriesInput{PageSize: 1001})

			return err
		}},
		{Name: "export tasks", Message: size("limit", "50"), Call: func() error {
			_, err := m.DescribeExportTasks(ctx, driver.DescribeExportTasksInput{PageSize: 51})

			return err
		}},
		{Name: "export without from", Message: null("from"), Call: export(time.Time{}, time.UnixMilli(1))},
		{Name: "export without to", Message: null("to"), Call: export(time.UnixMilli(0), time.Time{})},
		{Name: "streams and prefix", Message: "logStreamNames and logStreamNamePrefix are mutually exclusive", Call: func() error {
			_, err := m.FilterLogEvents(ctx, &driver.FilterLogEventsInput{
				LogGroup: "none", LogStreamNames: []string{"a"}, LogStreamNamePrefix: "b",
			})

			return err
		}},
	})
}

// TestFilterLogEventsStreams searches the streams a request selects, before the
// limit counts.
func TestFilterLogEventsStreams(t *testing.T) {
	m, ctx := newTestMock(), context.Background()

	if _, err := m.CreateLogGroup(ctx, driver.LogGroupConfig{Name: "g"}); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"app-1", "app-2", "web-1"} {
		if _, err := m.CreateLogStream(ctx, "g", name); err != nil {
			t.Fatal(err)
		}

		if err := m.PutLogEvents(ctx, "g", name, []driver.LogEvent{{Timestamp: m.opts.Clock.Now(), Message: name}}); err != nil {
			t.Fatal(err)
		}
	}

	for name, tc := range map[string]struct {
		in   driver.FilterLogEventsInput
		want int
	}{
		"all":    {driver.FilterLogEventsInput{}, 3},
		"names":  {driver.FilterLogEventsInput{LogStreamNames: []string{"app-2", "web-1", "none"}}, 2},
		"prefix": {driver.FilterLogEventsInput{LogStreamNamePrefix: "app-"}, 2},
		"limit":  {driver.FilterLogEventsInput{LogStreamNamePrefix: "web-", Limit: 1}, 1},
	} {
		tc.in.LogGroup = "g"

		events, err := m.FilterLogEvents(ctx, &tc.in)
		if err != nil || len(events) != tc.want {
			t.Errorf("%s: events = %v, %v, want %d", name, events, err, tc.want)
		}
	}
}
