package servetest

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Mode is one way of carrying state across a round trip.
type Mode int

// The round-trip modes, in the order Run drives them.
const (
	ModeAdminRestore        Mode = iota // GET snapshot, reset, POST it back
	ModeRewind                          // save named, reset, rewind
	ModeCrossProcessRestore             // cloudemu snapshot save on A, start B on the same home, snapshot load
	ModeGraceful                        // --persist on-shutdown, StopGraceful, start again
	ModeCrash                           // --persist on-request, mtime barrier, StopCrash, start again
	ModeVolume                          // Docker only: named volume, docker rm -v, docker run
)

// String gives the subtest name of the mode.
func (m Mode) String() string {
	switch m {
	case ModeAdminRestore:
		return "admin-restore"
	case ModeRewind:
		return "rewind"
	case ModeCrossProcessRestore:
		return "cross-process-restore"
	case ModeGraceful:
		return "graceful"
	case ModeCrash:
		return "crash"
	case ModeVolume:
		return "volume"
	default:
		return "mode-" + strconv.Itoa(int(m))
	}
}

// Gap marks a row that fails today because of open architecture issues or
// deferrals. It is the one expected-failure mechanism: the row turns strict
// the moment the Gap is removed, and a Gap that stops failing fails the test.
type Gap struct {
	Issues  []string // open issue ids, or ids of Deferrals rows, from internal/archguard/RULES.md
	Symptom string   // regexp the failure must match; any other failure fails the test
	Modes   []Mode   // round-trip modes that fail today; nil means all
	Flaky   bool     // may pass today; not strict about passing
	Log     []string // log-scan findings expected while the issues are open
}

// In returns the gap when it covers mode m and nil otherwise, so a row is
// strict in the modes that already pass.
func (g *Gap) In(m Mode) *Gap {
	if g == nil || len(g.Modes) == 0 || slices.Contains(g.Modes, m) {
		return g
	}

	return nil
}

// Expect runs fn. With no gap fn must succeed. With a gap, a failure matching
// Symptom logs "known gap <ids>" and passes, any other failure fails, and a
// success fails with "<ids> fixed here: remove the Gap" unless the gap is
// Flaky. A gap naming an id that is not open in internal/archguard/RULES.md fails, so
// the commit that fixes one of several issues, or deletes a Deferrals row,
// narrows the gap.
func Expect(tb testing.TB, gap *Gap, name string, fn func() error) {
	tb.Helper()

	var issues map[string]Issue

	if gap != nil {
		var err error
		if issues, err = gapIssues(); err != nil {
			tb.Fatalf("servetest: %v", err)
		}
	}

	expect(tb, issues, gap, name, fn)
}

// gapIssues returns what a Gap may name, keyed by id: the issues of
// internal/archguard/RULES.md, and every row of its Deferrals table as an open issue.
func gapIssues() (map[string]Issue, error) {
	issues, err := Issues()
	if err != nil {
		return nil, err
	}

	deferrals, err := Deferrals()
	if err != nil {
		return nil, err
	}

	for _, d := range deferrals {
		issues[d.ID] = Issue{ID: d.ID, Status: StatusOpen, GitHub: d.GitHub, Title: d.What}
	}

	return issues, nil
}

func expect(tb testing.TB, issues map[string]Issue, gap *Gap, name string, fn func() error) {
	tb.Helper()

	if gap == nil {
		if err := fn(); err != nil {
			tb.Errorf("%s: %v", name, err)
		}

		return
	}

	re := validateGap(tb, issues, gap)
	ids := strings.Join(gap.Issues, ", ")
	err := fn()

	switch {
	case err == nil && gap.Flaky:
		tb.Logf("%s: flaky gap %s passed this run", name, ids)
	case err == nil:
		tb.Errorf("%s: %s fixed here: remove the Gap", name, ids)
	case re != nil && re.MatchString(err.Error()):
		tb.Logf("%s: known gap %s: %v", name, ids, err)
	default:
		tb.Errorf("%s: unexpected failure (gap %s expects %q): %v", name, ids, gap.Symptom, err)
	}
}

// validateGap reports every id that is unknown or not open, and returns the
// compiled Symptom.
func validateGap(tb testing.TB, issues map[string]Issue, gap *Gap) *regexp.Regexp {
	tb.Helper()

	if len(gap.Issues) == 0 {
		tb.Errorf("servetest: a Gap names at least one issue id")
	}

	for _, id := range gap.Issues {
		is, ok := issues[id]

		switch {
		case !ok:
			tb.Errorf("servetest: Gap names %s, which is not in internal/archguard/RULES.md", id)
		case is.Status != StatusOpen:
			tb.Errorf("servetest: Gap names %s, which is %s: remove it from the Gap", id, is.Status)
		}
	}

	for _, l := range gap.Log {
		if !slices.Contains(logPatterns(), l) {
			tb.Errorf("servetest: Gap.Log names %q, which the log scan does not look for", l)
		}
	}

	if gap.Symptom == "" {
		return nil
	}

	re, err := regexp.Compile(gap.Symptom)
	if err != nil {
		tb.Errorf("servetest: Gap.Symptom: %v", err)
	}

	return re
}
