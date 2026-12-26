package eventbridgescheduler_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/eventbridgescheduler/driver"
)

func isValidationException(err error) bool {
	var apiErr *driver.APIError

	return errors.As(err, &apiErr) && apiErr.Exception == driver.ExValidation
}

func TestScheduleExpressionSyntax(t *testing.T) {
	ctx := context.Background()

	for _, expr := range []string{
		"rate(1 minute)", "rate(5 minutes)", "rate(1 hours)", "rate(3 days)",
		"cron(0 12 * * ? *)", "cron(15 10 ? * 6L 2026-2027)", "at(2026-12-31T23:59:59)",
	} {
		m := newMock()
		in := scheduleInput("s", "")
		in.ScheduleExpression = expr

		if _, err := m.CreateSchedule(ctx, in); err != nil {
			t.Errorf("CreateSchedule(%q): %v", expr, err)
		}
	}

	m := newMock()
	_, err := m.CreateSchedule(ctx, scheduleInput("existing", ""))
	requireNoError(t, err)

	for _, expr := range []string{
		"every 5 minutes", "rate(5)", "rate(0 minutes)", "rate(-1 hours)", "rate(five minutes)", "rate(5 weeks)",
		"rate(5 minutes", "RATE(5 minutes)", "cron(0 12 * * ?)", "cron()", "at(2026-12-31)", "at(2026-02-30T10:00:00)",
		"at(2026-12-31T23:59:59Z)", "at(2026-12-31T23:59:59.5)", "cron(0 12 * * ? " + strings.Repeat("2", 256) + ")",
	} {
		in := scheduleInput("new", "")
		in.ScheduleExpression = expr

		if _, err := m.CreateSchedule(ctx, in); !isValidationException(err) {
			t.Errorf("CreateSchedule(%q) = %v, want ValidationException", expr, err)
		}

		in.Name = "existing"
		if _, err := m.UpdateSchedule(ctx, in); !isValidationException(err) {
			t.Errorf("UpdateSchedule(%q) = %v, want ValidationException", expr, err)
		}
	}

	got, err := m.GetSchedule(ctx, "", "existing")
	requireNoError(t, err)

	if got.ScheduleExpression != "rate(1 hour)" {
		t.Errorf("a refused update changed the expression to %q", got.ScheduleExpression)
	}
}

func TestListPageBounds(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	lists := map[string]func(driver.Page) (int, error){
		"ListSchedules": func(p driver.Page) (int, error) {
			out, _, err := m.ListSchedules(ctx, driver.ScheduleFilter{Page: p})
			return len(out), err
		},
		"ListScheduleGroups": func(p driver.Page) (int, error) {
			out, _, err := m.ListScheduleGroups(ctx, driver.GroupFilter{Page: p})
			return len(out), err
		},
	}

	_, err := m.CreateSchedule(ctx, scheduleInput("s", ""))
	requireNoError(t, err)

	for name, list := range lists {
		for _, page := range []driver.Page{
			{MaxResults: 101}, {MaxResults: -1}, {NextToken: "not a token"}, {NextToken: "-3"},
		} {
			if _, err := list(page); !isValidationException(err) {
				t.Errorf("%s(%+v) = %v, want ValidationException", name, page, err)
			}
		}

		if n, err := list(driver.Page{MaxResults: 100}); err != nil || n != 1 {
			t.Errorf("%s with MaxResults 100 = %d items, %v; want 1", name, n, err)
		}
	}
}
