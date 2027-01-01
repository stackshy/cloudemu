package cron_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/cron"
)

func TestNext(t *testing.T) {
	after := time.Date(2026, 1, 1, 10, 0, 30, 0, time.UTC) // a Thursday

	for expr, want := range map[string]string{
		"* * * * *":        "2026-01-01 10:01",
		"*/15 9-17 * *  *": "2026-01-01 10:15",
		"0 0 * * sun":      "2026-01-04 00:00",
		"0 0 * * 7":        "2026-01-04 00:00",
		"30 6 15 * MON":    "2026-01-05 06:30",
		"0 0 29 2 *":       "2028-02-29 00:00",
	} {
		s, ok := cron.Parse(expr)
		if !ok {
			t.Errorf("Parse(%q) failed", expr)
			continue
		}

		if got, ok := s.Next(after, time.UTC); !ok || got.Format("2006-01-02 15:04") != want {
			t.Errorf("Next(%q) = %v, %v, want %s", expr, got, ok, want)
		}
	}

	never, _ := cron.Parse("0 0 30 2 *")
	if at, ok := never.Next(after, time.UTC); ok {
		t.Errorf("30 February fired at %v", at)
	}
}

func TestParseRejects(t *testing.T) {
	for _, expr := range []string{"", "* * * *", "0 0 * * * *", "60 * * * *", "*/0 * * * *", "5-1 * * * *", "+5 * * * *", "0 0 * foo *"} {
		if _, ok := cron.Parse(expr); ok {
			t.Errorf("Parse(%q) should fail", expr)
		}
	}
}
