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

	// Rounding up fills in the time only: a missing month or day is the first one.
	for expr, want := range map[string]string{
		"2024": "2024-01-01T23:59:59.999Z", "2024-02": "2024-02-01T23:59:59.999Z", "2024-02-03T04": "2024-02-03T04:59:59.999Z",
		"2024||/y": "2024-12-31T23:59:59.999Z", "2024-01-31||+1M": "2024-02-29T00:00:00Z", "2024-02-29||-1y": "2023-02-28T00:00:00Z",
		"2024-01-01||+1d": "2024-01-02T00:00:00Z", "2024-01-01||": "2024-01-01T00:00:00Z", "2024-01-01||/d": "2024-01-01T23:59:59.999Z",
		"2024-01-01||+1d/d": "2024-01-02T23:59:59.999Z", "2024-01-01||/d+1h": "2024-01-02T00:59:59.999Z",
		"now+2147483647s": "2094-04-02T15:14:07Z",
	} {
		ms, ok := resolveDate(expr, defaultDateFormat, testNow, true)
		if got := time.UnixMilli(ms).UTC().Format(time.RFC3339Nano); !ok || got != want {
			t.Errorf("resolveDate(%s) rounded up = %s %v, want %s", expr, got, ok, want)
		}
	}

	if ms, ok := resolveDate("now+2147483647h", defaultDateFormat, testNow, false); !ok || ms != testNow.UnixMilli()+2147483647*time.Hour.Milliseconds() {
		t.Errorf("adding many hours = %d %v", ms, ok)
	}

	for _, expr := range []string{"now/2d", "now+2147483647y", "now+1", "now*1d"} {
		if ms, ok := resolveDate(expr, defaultDateFormat, testNow, false); ok {
			t.Errorf("resolveDate(%s) = %d, want an error", expr, ms)
		}
	}
}

// The expected tokens are those of Lucene 9.7.
func TestTokensLikeLucene(t *testing.T) {
	const wave, man = "\U0001f44b", "\U0001f468"

	for in, want := range map[string]string{
		"go" + wave + "x":                      "go|" + wave + "|x",
		wave + wave:                            wave + "|" + wave,
		wave + "\U0001f3fd_":                   wave + "\U0001f3fd",
		man + "\u200d\U0001f4bb":               man + "\u200d\U0001f4bb",
		man + "\u200da":                        man + "\u200d|a",
		"a\u200d" + wave:                       "a\u200d|" + wave,
		"a\U0001f1eb\U0001f1f7\U0001f1ebb":     "a|\U0001f1eb\U0001f1f7|b",
		"1\ufe0f\u20e3 #\u20e3 12\ufe0f\u20e3": "1\ufe0f\u20e3|#\u20e3|12\ufe0f\u20e3",
		"\u2764\ufe0f \u2764\ufe0e \u00a9":     "\u2764\ufe0f|\u2764|\u00a9",
		wave + "\u0301":                        wave + "\u0301",
		"_ __ a_ \u0301":                       "a_",
		`אב"גד אב' ג'ד`:                        `אב"גד|אב'|ג'ד`,
		`אב" "אב a"b a' אב'1`:                  `אב|אב|a|b|a|אב'|1`,
	} {
		if got := strings.Join(analyze("", in), "|"); got != want {
			t.Errorf("analyze(%+q) = %+q, want %+q", in, got, want)
		}
	}

	for in, want := range map[string]string{
		"a\u00a0b c\u2007d\u202fe\u001cf\u0085g\u2003h": "a\u00a0b|c\u2007d\u202fe|f\u0085g|h",
		strings.Repeat("x", 300):                        strings.Repeat("x", 255) + "|" + strings.Repeat("x", 45),
		strings.Repeat("x", 254) + wave + "x":           strings.Repeat("x", 254) + wave + "|x",
	} {
		if got := strings.Join(analyze(analyzerWhitespace, in), "|"); got != want {
			t.Errorf("whitespace: analyze(%+q) = %+q, want %+q", in, got, want)
		}
	}

	if got := analyze(analyzerSimple, strings.Repeat("X", 256)+"1y"); len(got) != 3 || len(got[0]) != 255 || got[2] != "y" {
		t.Errorf("simple = %q", got)
	}
}
