// Command runcheck checks the go test -json output of one CI step, so a step
// cannot pass with its rows skipped or filtered away:
//
//   - no test and no package failed;
//   - every skip printed a servetest marker (servetest-skip(<reason>)), and
//     the only markers are other-leg and other-mode: a test another job runs;
//   - exactly the rows listed for the step and leg passed. A row is a test
//     with no subtests; rows/<step>/<leg>.txt lists them by name, so a new row
//     cannot stand in for a lost one. In the nightly steps, which pull requests
//     do not run, an unlisted row is only a warning;
//   - at least the step's minimum number of rows passed. The minimums are in
//     rows.txt, one line per step and leg. The Terraform steps count and list
//     only the rows of TestTerraformLifecycle, so the guard and unit tests of
//     contrib/terraform cannot stand in for a fixture that lost its lifecycle
//     steps. A half of a Terraform leg (terraform/aws-serve-1) has to pass
//     each listed row of its half, and no other.
//
// The CI steps run it right after go test, as a plain command line:
//
//	go -C "$GITHUB_WORKSPACE" run ./internal/servetest/runcheck -rows <step>/<leg> "$RUNNER_TEMP/<file>.json"
//
// To add the rows of a CI run to the lists, download its artifacts and run it
// from the repository root:
//
//	gh run download <run id> -D <dir>
//	go run ./internal/servetest/runcheck -update <dir>
//
// TestGuardRealUserLegs keeps every go test -json step of the Real-user,
// Terraform and nightly jobs on it, TestGuardEveryModuleChecked every contrib
// module, and TestGuardRowFloorsOnlyRise keeps the minimums from going down and
// the lists from losing a row.
package main

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/servetest/rowset"
)

//go:embed rows.txt
var rowsFile string

// allowedSkips are the skip reasons a CI step accepts: a test of another leg
// or of the other mode (binary or Docker image). Every other servetest skip
// (heavy, real-user-job, tool-missing) means a row did not run.
func allowedSkips() []string { return []string{"other-leg", "other-mode"} }

// lifecycleTest is the test of contrib/terraform whose rows are the
// fixtures' lifecycle steps.
const lifecycleTest = "TestTerraformLifecycle"

// countedTests names, by step, the one top-level test whose rows count
// toward the step's minimum. A step not listed counts every row. Failures
// and skips are checked on every test either way.
func countedTests() map[string]string {
	return map[string]string{"terraform": lifecycleTest, "realuser-terraform": lifecycleTest}
}

// rowsLabel names what a step counts: rows, or the rows of one test.
func rowsLabel(counted string) string {
	if counted == "" {
		return "rows"
	}

	return "rows of " + counted
}

var marker = regexp.MustCompile(`servetest-skip\(([a-z-]+)\)`)

// Exit codes: the step passed, broke a rule, or runcheck could not check it.
const (
	exitOK       = 0
	exitProblems = 1
	exitUsage    = 2
)

// The go test -json actions runcheck reads.
const (
	actionOutput = "output"
	actionPass   = "pass"
	actionFail   = "fail"
	actionSkip   = "skip"
)

const (
	rowFields = 2 // "<step>/<leg> <minimum>"
	fileMode  = 0o600
	lineStart = 64 << 10
	lineMax   = 16 << 20 // a test can print long lines
)

var (
	errNoEvents  = errors.New("no go test -json events")
	errRowLine   = errors.New("want <step>/<leg> <minimum>")
	errMinimum   = errors.New("the minimum is not a number of at least 1")
	errDuplicate = errors.New("listed twice")
)

// event is one line of go test -json.
type event struct {
	Action  string
	Package string
	Test    string
	Output  string
}

type testKey struct{ pkg, test string }

// report is what one run did.
type report struct {
	final    map[testKey]string
	passed   int            // rows (tests without subtests) that passed
	skipped  map[string]int // skipped rows by marker
	problems []string
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("runcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)

	key := fs.String("rows", "", "the step and leg whose minimum applies, as in rows.txt (for example realuser-binary/aws)")

	skip := fs.String("skip", "", "the -skip pattern go test ran with: the rows it leaves out are not asked for")

	update := fs.String("update", "", "add the rows that passed in the CI artifacts under this directory to the row lists")

	if err := fs.Parse(args); err != nil || (*key == "") == (*update == "") || (*update == "" && fs.NArg() != 1) {
		fmt.Fprintln(stderr, "usage: runcheck -rows <step>/<leg> <go test -json file>\n       runcheck -update <gh run download directory>")

		return exitUsage
	}

	floors, err := parseRows(rowsFile)
	if err != nil {
		fmt.Fprintf(stderr, "runcheck: rows.txt: %v\n", err)

		return exitUsage
	}

	if *update != "" {
		if err = updateRows(*update, filepath.FromSlash(path.Dir(rowsDir)), floors, stdout); err != nil {
			fmt.Fprintf(stderr, "runcheck: %v\n", err)

			return exitUsage
		}

		return exitOK
	}

	left, err := rowset.Compile(*skip)
	if err != nil {
		fmt.Fprintf(stderr, "runcheck: -skip: %v\n", err)

		return exitUsage
	}

	want, err := wantedRows(rowLists, floors, *key, left)
	if err != nil {
		fmt.Fprintf(stderr, "runcheck: %v\n", err)

		return exitUsage
	}

	return checkFile(fs.Arg(0), want, stdout, stderr)
}

// checkFile checks the go test -json output in file against the rows want.
func checkFile(file string, want wanted, stdout, stderr io.Writer) int {
	f, err := os.Open(file)
	if err != nil {
		fmt.Fprintf(stderr, "runcheck: %v\n", err)

		return exitUsage
	}
	defer f.Close()

	step, _, _ := strings.Cut(want.key, "/")
	counted := countedTests()[step]

	rep, err := check(f, want.minimum, counted)
	if err != nil {
		fmt.Fprintf(stderr, "runcheck: %s: %v\n", file, err)

		return exitUsage
	}

	missing, unlisted := compareRows(rep.final, counted, want.rows)
	rep.problems = append(rep.problems, reportRows(stdout, want.key, missing, unlisted)...)

	summary := fmt.Sprintf("runcheck %s: %d %s passed (%d listed, minimum %d), skipped %s", want.name, rep.passed,
		rowsLabel(counted), len(want.rows), want.minimum, skipSummary(rep.skipped))
	fmt.Fprintln(stdout, summary)
	writeStepSummary(summary)

	for _, p := range rep.problems {
		fmt.Fprintf(stdout, "::error::%s\n", p)
	}

	if len(rep.problems) > 0 {
		return exitProblems
	}

	return exitOK
}

// check reads go test -json output and reports the rows that passed and
// every way the run breaks the rules. With counted set, only the rows of
// that top-level test count toward the minimum.
func check(r io.Reader, minimum int, counted string) (report, error) {
	final, markers, problems, err := readEvents(r)
	if err != nil {
		return report{}, err
	}

	rep := judge(final, markers, counted)
	rep.problems = append(problems, rep.problems...)

	if rep.passed < minimum {
		rep.problems = append(rep.problems, fmt.Sprintf("%d %s passed, want at least %d (rows.txt): a filter, a skip or a "+
			"removed row or step dropped rows this step must run", rep.passed, rowsLabel(counted), minimum))
	}

	return rep, nil
}

// readEvents returns the last action of every test and package, the skip
// markers each printed, and a problem for every marker CI does not allow.
func readEvents(r io.Reader) (final map[testKey]string, markers map[testKey][]string, problems []string, err error) {
	final, markers = map[testKey]string{}, map[testKey][]string{}

	var events int

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, lineStart), lineMax)

	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Action == "" {
			continue // a line go test -json did not write
		}

		events++

		k := testKey{e.Package, e.Test}

		switch e.Action {
		case actionOutput:
			for _, m := range marker.FindAllStringSubmatch(e.Output, -1) {
				markers[k] = append(markers[k], m[1])

				if !slices.Contains(allowedSkips(), m[1]) {
					problems = append(problems, fmt.Sprintf("%s %s: skip marker servetest-skip(%s): in CI only %v may skip",
						e.Package, e.Test, m[1], allowedSkips()))
				}
			}
		case actionPass, actionFail, actionSkip:
			final[k] = e.Action
		}
	}

	if err := sc.Err(); err != nil {
		return nil, nil, nil, err
	}

	if events == 0 {
		return nil, nil, nil, errNoEvents
	}

	return final, markers, problems, nil
}

// judge counts the rows that passed (of counted, when set) and the allowed
// skips, and reports failures and skips without a marker.
func judge(final map[testKey]string, markers map[testKey][]string, counted string) report {
	rep := report{final: final, skipped: map[string]int{}}
	rows := leaves(final)

	for _, k := range slices.SortedFunc(maps.Keys(final), compareKeys) {
		if p := problem(k, final[k], markers[k]); p != "" {
			rep.problems = append(rep.problems, p)

			continue
		}

		switch {
		case !rows[k]:
		case final[k] == actionSkip:
			for _, m := range markers[k] {
				rep.skipped[m]++
			}
		case final[k] == actionPass && countsToward(k.test, counted):
			rep.passed++
		}
	}

	return rep
}

// countsToward reports whether a row is counted: every row, or only a row
// of the top-level test counted.
func countsToward(test, counted string) bool {
	return counted == "" || test == counted || strings.HasPrefix(test, counted+"/")
}

// problem reports a failed test or package, or a test that skipped without
// a servetest marker.
func problem(k testKey, action string, markers []string) string {
	switch {
	case action == actionFail && k.test == "":
		return fmt.Sprintf("package %s failed", k.pkg)
	case action == actionFail:
		return fmt.Sprintf("%s %s failed", k.pkg, k.test)
	case action == actionSkip && k.test != "" && len(markers) == 0:
		return fmt.Sprintf("%s %s skipped without a servetest marker: skip through servetest "+
			"(SkipOtherLeg, RequireTool, ToolUnusable, Heavy), so CI can tell an allowed skip from a hidden one", k.pkg, k.test)
	}

	return ""
}

// leaves returns the tests that have no subtest in the run.
func leaves(final map[testKey]string) map[testKey]bool {
	out := map[testKey]bool{}

	for k := range final {
		if k.test != "" {
			out[k] = true
		}
	}

	for k := range final {
		if k.test == "" {
			continue
		}

		parent := k.test

		for {
			i := strings.LastIndex(parent, "/")
			if i < 0 {
				break
			}

			parent = parent[:i]
			delete(out, testKey{k.pkg, parent})
		}
	}

	return out
}

func compareKeys(a, b testKey) int {
	if c := strings.Compare(a.pkg, b.pkg); c != 0 {
		return c
	}

	return strings.Compare(a.test, b.test)
}

func skipSummary(skipped map[string]int) string {
	if len(skipped) == 0 {
		return "none"
	}

	var parts []string

	for _, m := range slices.Sorted(maps.Keys(skipped)) {
		parts = append(parts, fmt.Sprintf("%s %d", m, skipped[m]))
	}

	return strings.Join(parts, ", ")
}

// writeStepSummary adds the summary to the job summary page, so a green run
// shows how many rows each step ran.
func writeStepSummary(line string) {
	path := os.Getenv("GITHUB_STEP_SUMMARY")
	if path == "" {
		return
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, fileMode) //nolint:gosec // the runner names this file
	if err != nil {
		return
	}
	defer f.Close()

	fmt.Fprintf(f, "- %s\n", line)
}

// parseRows reads rows.txt: "<step>/<leg> <minimum>" or "<step> <minimum>"
// per line, # comments, every minimum at least 1, no key twice.
func parseRows(text string) (map[string]int, error) {
	out := map[string]int{}

	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) != rowFields {
			return nil, fmt.Errorf("line %d: %w, got %q", i+1, errRowLine, line)
		}

		n, err := strconv.Atoi(fields[1])
		if err != nil || n < 1 {
			return nil, fmt.Errorf("line %d: %q: %w", i+1, fields[1], errMinimum)
		}

		if _, dup := out[fields[0]]; dup {
			return nil, fmt.Errorf("line %d: %s is %w", i+1, fields[0], errDuplicate)
		}

		out[fields[0]] = n
	}

	return out, nil
}
