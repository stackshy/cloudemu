package servetest

import (
	"fmt"
	"regexp"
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

// raceHeader starts a race detector report and raceRule ends it.
const (
	raceHeader = "WARNING: DATA RACE"
	raceRule   = "=================="
)

// raceAccess is the line that opens each access of a report: "Write at 0x..
// by goroutine 7:", "Previous read at ...".
var raceAccess = regexp.MustCompile(`^(Previous )?(read|write|Read|Write) at 0x[0-9a-f]+`)

// raceReports returns every distinct data race in log with its report in
// full, so a failing row shows both stacks and not only the tail of the log.
// Two reports are the same race when both accesses start in the same
// function; the first report is printed, with how many times it came.
func raceReports(log string) string {
	var (
		order  []string
		blocks = map[string][]string{}
		counts = map[string]int{}
		lines  = strings.Split(log, "\n")
		start  = -1
	)

	for n, line := range lines {
		switch {
		case strings.Contains(line, raceHeader):
			start = n
		case start >= 0 && strings.TrimSpace(line) == raceRule:
			block := lines[start:n]

			key := raceKey(block)
			if counts[key] == 0 {
				order = append(order, key)
				blocks[key] = block
			}

			counts[key]++
			start = -1
		}
	}

	var b strings.Builder

	for n, key := range order {
		fmt.Fprintf(&b, "data race %d of %d, reported %d time(s):\n%s\n", n+1, len(order), counts[key], strings.Join(blocks[key], "\n"))
	}

	return b.String()
}

// raceKey is the kind and the first frame of every access in a report.
func raceKey(block []string) string {
	var key []string

	for n, line := range block {
		if m := raceAccess.FindStringSubmatch(strings.TrimSpace(line)); m != nil && n+1 < len(block) {
			key = append(key, m[1]+strings.ToLower(m[2])+" "+strings.TrimSpace(block[n+1]))
		}
	}

	return strings.Join(key, "\n")
}

// checkLog fails the test for every finding in log that gap does not expect,
// and for every finding gap expects that is gone.
func checkLog(tb testing.TB, log string, gap *Gap) {
	tb.Helper()

	var issues map[string]Issue

	if gap != nil {
		var err error
		if issues, err = gapIssues(); err != nil {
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
