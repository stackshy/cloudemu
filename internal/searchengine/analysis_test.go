package searchengine

import (
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)

func TestTokensAndDates(t *testing.T) {
	for in, want := range map[string]string{
		"Hello, World!": "hello world", "it's 3.14 e-mail foo_bar": "it's 3.14 e mail foo_bar", "": "", "日本": "日 本",
	} {
		if got := strings.Join(analyze("", in), " "); got != want {
			t.Errorf("analyze(%q) = %q, want %q", in, got, want)
		}
	}

	for expr, want := range map[string]string{
		"now": "2026-03-15T12:00:00Z", "now-1d/d": "2026-03-14T00:00:00Z", "2024-02||+1M": "2024-03-01T00:00:00Z", "2024": "2024-01-01T00:00:00Z",
	} {
		ms, ok := resolveDate(expr, defaultDateFormat, testNow, false)
		if got := time.UnixMilli(ms).UTC().Format(time.RFC3339); !ok || got != want {
			t.Errorf("resolveDate(%s) = %s %v, want %s", expr, got, ok, want)
		}
	}

	if ms, _ := resolveDate("2024", defaultDateFormat, testNow, true); time.UnixMilli(ms).UTC().Year() != 2024 || time.UnixMilli(ms+1).UTC().Year() != 2025 {
		t.Errorf("rounding 2024 up = %d", ms)
	}
}
