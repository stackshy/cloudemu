package servetest

import (
	"slices"
	"strings"
	"testing"
)

// logPatterns are the lines that fail a test when serve writes them: a panic,
// a Go runtime fatal error, a handler panic net/http recovered, a background
// tick panic serverkit recovered, and a data race in race builds.
func logPatterns() []string {
	return []string{"panic:", "fatal error:", "http: panic serving", "tick panicked", "WARNING: DATA RACE"}
}

// scanLog returns each pattern the log contains, with the first line that has it.
func scanLog(log string) map[string]string {
	found := map[string]string{}

	for _, line := range strings.Split(log, "\n") {
		for _, p := range logPatterns() {
			if _, seen := found[p]; !seen && strings.Contains(line, p) {
				found[p] = line
			}
		}
	}

	return found
}

// checkLog fails the test for every finding in log that gap does not expect,
// and for every finding gap expects that is gone.
func checkLog(tb testing.TB, log string, gap *Gap) {
	tb.Helper()

	var issues map[string]Issue

	if gap != nil {
		var err error
		if issues, err = Issues(); err != nil {
			tb.Errorf("servetest: %v", err)

			return
		}
	}

	checkFindings(tb, issues, scanLog(log), gap)
}

func checkFindings(tb testing.TB, issues map[string]Issue, found map[string]string, gap *Gap) {
	tb.Helper()

	if gap != nil {
		validateGap(tb, issues, gap)
	}

	for _, p := range logPatterns() {
		line, ok := found[p]
		expected := gap != nil && slices.Contains(gap.Log, p)

		switch {
		case ok && expected:
			tb.Logf("known gap %s: serve log has %q", strings.Join(gap.Issues, ", "), line)
		case ok:
			tb.Errorf("servetest: serve log has %q: %s", p, line)
		case expected && !gap.Flaky:
			tb.Errorf("servetest: %s fixed here: the serve log no longer has %q, remove it from the Gap", strings.Join(gap.Issues, ", "), p)
		}
	}
}
