package servetest

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Leg is one job of the CI real-user matrix.
type Leg string

// The CI legs. The round trips of the AWS state rows take longer than every
// other AWS test together, so they are a leg of their own.
const (
	LegAWS      Leg = "aws"
	LegAWSState Leg = "aws-state"
	LegAzure    Leg = "azure"
	LegGCP      Leg = "gcp"
	LegOther    Leg = "other"
)

// Legs returns the CI matrix. A guard compares it with ci.yml.
func Legs() []Leg { return []Leg{LegAWS, LegAWSState, LegAzure, LegGCP, LegOther} }

// Environment variables the harness reads.
const (
	envLeg           = "CLOUDEMU_LEG"
	envServe         = "CLOUDEMU_SERVE"
	envHeavy         = "CLOUDEMU_HEAVY"
	envScale         = "CLOUDEMU_SCALE"
	envRequireTools  = "CLOUDEMU_REQUIRE_TOOLS"
	envBin           = "CLOUDEMU_BIN"
	envImage         = "CLOUDEMU_IMAGE"
	envServeRace     = "CLOUDEMU_SERVE_RACE"
	envPortBase      = "CLOUDEMU_PORT_BASE"
	envPortCount     = "CLOUDEMU_PORT_COUNT"
	serveGuardsValue = "guards"
)

// Skip markers. Every skip servetest emits starts with one of them.
const (
	markerOtherLeg    = "servetest-skip(other-leg)"
	markerOtherMode   = "servetest-skip(other-mode)"
	markerRealUserJob = "servetest-skip(real-user-job)"
	markerHeavy       = "servetest-skip(heavy)"
	markerToolMissing = "servetest-skip(tool-missing)"
	markerShort       = "servetest-skip(short)"
)

func skipf(tb testing.TB, marker, format string, args ...any) {
	tb.Helper()
	tb.Skipf(marker+": "+format, args...)
}

// SkipOtherLeg skips a test another CI job runs, with
// servetest-skip(other-leg), for a selection the harness does not know (a
// Terraform leg or backend). what names the test's part, job this run's
// selection.
func SkipOtherLeg(tb testing.TB, what, job string) {
	tb.Helper()
	skipf(tb, markerOtherLeg, "%s, this job runs %s", what, job)
}

// ToolUnusable is RequireTool for a tool that is installed but cannot do the
// test's work on this host: it skips with servetest-skip(tool-missing), or
// fails when CLOUDEMU_REQUIRE_TOOLS lists the tool.
func ToolUnusable(tb testing.TB, name, why string) {
	tb.Helper()

	if requiredTools()[name] {
		tb.Fatalf("servetest: %s lists %s, but it cannot run here: %s", envRequireTools, name, why)
	}

	skipf(tb, markerToolMissing, "%s cannot run here: %s", name, why)
}

// Heavy skips the test unless CLOUDEMU_HEAVY=1. The real-user legs, the
// nightly run and local runs on demand set it.
func Heavy(tb testing.TB) {
	tb.Helper()

	if os.Getenv(envHeavy) != "1" {
		skipf(tb, markerHeavy, "set %s=1 to run it", envHeavy)
	}
}

// SkipInShort skips the test under go test -short with
// servetest-skip(short), for a test that builds and runs serve. The
// Real-user legs never pass -short, and their skip check fails on this
// marker.
func SkipInShort(tb testing.TB, what string) {
	tb.Helper()

	if testing.Short() {
		skipf(tb, markerShort, "%s; skipped in -short", what)
	}
}

// Size returns large under CLOUDEMU_SCALE=1 (nightly and manual dispatch) and
// pr otherwise.
func Size(pr, large int) int {
	if os.Getenv(envScale) == "1" {
		return large
	}

	return pr
}

// admit applies the leg and job rules before an instance starts.
func admit(tb testing.TB, leg Leg, inTestJob bool) {
	tb.Helper()

	if leg == "" {
		tb.Fatalf("servetest: declare the CI leg with servetest.WithLeg(...)")
	}

	// An unknown leg would skip as another leg's in every job.
	if !slices.Contains(Legs(), leg) {
		tb.Fatalf("servetest: leg %q is not a CI leg %v", leg, Legs())
	}

	want := jobLeg(tb)

	if os.Getenv(envServe) == serveGuardsValue && !inTestJob {
		skipf(tb, markerRealUserJob, "runs in the Real-user job, not the Test job")
	}

	if want != "" && want != leg {
		skipf(tb, markerOtherLeg, "leg %s, this job runs %s", leg, want)
	}
}

// jobLeg returns the leg this job runs (CLOUDEMU_LEG), "" for every leg. A
// value that is not a CI leg fails the test: every row would skip as another
// leg's and the job would pass on nothing.
func jobLeg(tb testing.TB) Leg {
	tb.Helper()

	want := Leg(os.Getenv(envLeg))
	if want != "" && !slices.Contains(Legs(), want) {
		tb.Fatalf("servetest: %s=%s is not a CI leg %v", envLeg, want, Legs())
	}

	return want
}

// requiredTools returns the tools CLOUDEMU_REQUIRE_TOOLS lists.
func requiredTools() map[string]bool {
	out := map[string]bool{}

	for _, name := range strings.Split(os.Getenv(envRequireTools), ",") {
		if name = strings.TrimSpace(name); name != "" {
			out[name] = true
		}
	}

	return out
}

func envInt(name string) (int, bool) {
	v, err := strconv.Atoi(os.Getenv(name))
	if err != nil {
		return 0, false
	}

	return v, true
}
