package archguard

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/servetest/rowset"
)

// rowsFile holds the minimum rows of every step runcheck checks; rowListsDir
// holds their names.
const rowsFile = "internal/servetest/runcheck/rows.txt"

var (
	// runcheckLine is how a go test -json step checks its output: a plain
	// command line, so bash -e fails the step on it wherever it sits.
	runcheckLine = regexp.MustCompile(`^go -C "\$GITHUB_WORKSPACE" run \./internal/servetest/runcheck ` +
		`(?:-skip "\$SKIP" )?-rows "([a-z-]+)/(\$CLOUDEMU_LEG|\$CLOUDEMU_TF_LEG|all)" "\$RUNNER_TEMP/([a-z-]+\.json)"$`)
	// teeLine runs go test -json into a file under $RUNNER_TEMP.
	teeLine  = regexp.MustCompile(`^go test (.* )?-json .*\| tee "\$RUNNER_TEMP/([a-z-]+\.json)" > /dev/null$`)
	stepLegs = regexp.MustCompile(`matrix\.leg == '([a-z0-9-]+)'`)
	// weakening matches what lets a failing line pass: an or-list, a
	// negation, turning -e or pipefail off, an early success exit.
	weakening = regexp.MustCompile(`\|\||^\s*!|set \+[eo]|\bexit 0\b|\btrap\b`)
)

// jsonStep is a go test -json step and the runcheck line that checks it.
type jsonStep struct {
	kind   string // the runcheck step name, for example realuser-binary
	leg    string // $CLOUDEMU_LEG, $CLOUDEMU_TF_LEG, or all in a job without legs
	goTest string // the go test line
}

// selectedSkip is how a job leaves out what a pull request of single services
// does not touch. SKIP is empty in every other run, and an empty pattern skips
// nothing.
const selectedSkip = ` -skip "$SKIP"`

// selectedSkips are the jobs that may use it, each with the output of the
// selection SKIP has to be.
func selectedSkips() map[string]string {
	return map[string]string{testLegName: "skip_tests", realUserLegName: "skip_rows", terraformLegName: "skip_fixtures"}
}

// checkSkip wants a step with selectedSkip to be in a job of selectedSkips and
// to take the pattern from the selection.
func checkSkip(job string, st ciStep) []string {
	want := "${{ needs.changes.outputs." + selectedSkips()[job] + " }}"

	if !strings.Contains(st.Run, "$SKIP") || selectedSkips()[job] != "" && st.Env["SKIP"] == want && !strings.Contains(st.Run, "SKIP=") {
		return nil
	}

	return []string{fmt.Sprintf("%q step %q may leave tests out only with SKIP from the selection of one of the jobs %v, got SKIP=%s",
		job, st.Name, selectedSkips(), st.Env["SKIP"])}
}

// parseJSONStep wants the step to run, under the default shell (bash -e)
// and set -o pipefail, one go test -json line into $RUNNER_TEMP/<file> and
// then the runcheck line on that file, both top-level commands, with
// nothing that lets a failing line pass. With selectedSkip on the go test line,
// runcheck gets the same pattern: it asks for every row the pattern leaves in.
func parseJSONStep(job string, st ciStep) (jsonStep, []string) {
	var (
		js       jsonStep
		out      []string
		teeFile  string
		checkRun bool
		skips    int // the go test and runcheck lines with selectedSkip
	)

	lines := strings.Split(strings.TrimSpace(st.Run), "\n")

	if st.Shell != "" {
		out = append(out, fmt.Sprintf("%q step %q must use the default shell (bash -e), got shell: %s", job, st.Name, st.Shell))
	}

	if strings.TrimSpace(lines[0]) != "set -o pipefail" {
		out = append(out, fmt.Sprintf("%q step %q must start with set -o pipefail", job, st.Name))
	}

	for _, line := range lines {
		if weakening.MatchString(line) {
			out = append(out, fmt.Sprintf("%q step %q: %q lets a failure pass", job, st.Name, strings.TrimSpace(line)))
		}

		if m := teeLine.FindStringSubmatch(line); m != nil {
			if teeFile != "" {
				out = append(out, fmt.Sprintf("%q step %q runs go test -json twice", job, st.Name))
			}

			teeFile, js.goTest = m[2], strings.Replace(line, selectedSkip, "", 1)

			if js.goTest != line {
				skips++
			}

			continue
		}

		m := runcheckLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}

		switch {
		case teeFile == "" || m[3] != teeFile:
			out = append(out, fmt.Sprintf("%q step %q: runcheck must read %s, the file go test -json wrote before it", job, st.Name, m[3]))
		case checkRun:
			out = append(out, fmt.Sprintf("%q step %q runs runcheck twice", job, st.Name))
		}

		checkRun, js.kind, js.leg = true, m[1], m[2]

		if strings.Contains(line, selectedSkip) {
			skips++
		}
	}

	if skips == 1 {
		out = append(out, fmt.Sprintf("%q step %q must give go test and runcheck the same%s", job, st.Name, selectedSkip))
	}

	out = append(out, checkSkip(job, st)...)

	if teeFile == "" || !checkRun {
		out = append(out, fmt.Sprintf("%q step %q must run go test -json ... | tee \"$RUNNER_TEMP/<file>.json\" > /dev/null and then, "+
			"as a line of its own, go -C \"$GITHUB_WORKSPACE\" run ./internal/servetest/runcheck -rows \"<step>/$CLOUDEMU_LEG\" "+
			"\"$RUNNER_TEMP/<file>.json\"", job, st.Name))
	}

	return js, out
}

// filtersTests reports whether a go test line filters or shortens its run.
func filtersTests(goTest string) bool {
	for _, f := range strings.Fields(goTest) {
		if f == "-short" || strings.HasPrefix(f, "-run") || strings.HasPrefix(f, "-skip") {
			return true
		}
	}

	return false
}

// legsOf returns the legs a runcheck step checks: all in a job without
// legs, else the matrix legs its condition names (matrix.leg == '<leg>'),
// or every leg of the job.
func legsOf(j ciJob, st ciStep, js jsonStep) []string {
	if js.leg == "all" {
		return []string{"all"}
	}

	all := matrixValues(j.Strategy.Matrix["leg"])

	var named []string
	for _, m := range stepLegs.FindAllStringSubmatch(st.If, -1) {
		named = append(named, m[1])
	}

	if len(named) == 0 {
		return all
	}

	return named
}

// checkRowsFile wants every runcheck step of the workflow, in every leg it
// runs in, to have a minimum in rows.txt, every leg a step names to be a
// leg of its job (or all, in a job without legs), and every line of
// rows.txt to be such a step and leg.
func checkRowsFile(wf ciWorkflow, root string) []string {
	floors, err := readRows(filepath.Join(root, rowsFile))
	if err != nil {
		return []string{err.Error()}
	}

	var out []string

	used := map[string]bool{}

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		j := wf.Jobs[id]
		all := matrixValues(j.Strategy.Matrix["leg"])

		for _, st := range j.Steps {
			if !strings.Contains(st.Run, "./internal/servetest/runcheck") {
				continue
			}

			js, problems := parseJSONStep(j.Name, st)
			out = append(out, problems...)

			if js.kind == "" {
				continue
			}

			for _, leg := range legsOf(j, st, js) {
				whole, half := rowset.CutHalf(leg)
				key := js.kind + "/" + whole

				switch {
				case half != 0 && !bothHalves(all, whole):
					out = append(out, fmt.Sprintf("%q runs %s, but not both halves of %s: %v", j.Name, leg, whole, all))
				case (leg == "all") != (len(all) == 0), leg != "all" && !slices.Contains(all, leg):
					out = append(out, fmt.Sprintf("%q step %q checks leg %s, but the job's legs are %v", j.Name, st.Name, leg, all))
				case floors[key] < 1:
					out = append(out, fmt.Sprintf("%s has no minimum for %s (%q step %q)", rowsFile, key, j.Name, st.Name))
				}

				used[key] = true
			}
		}
	}

	for _, key := range slices.Sorted(maps.Keys(floors)) {
		if !used[key] {
			out = append(out, fmt.Sprintf("%s lists %s, which no CI step checks", rowsFile, key))
		}
	}

	return out
}

// bothHalves reports whether legs has each half of whole.
func bothHalves(legs []string, whole string) bool {
	return !slices.ContainsFunc(rowset.Halves(), func(h int) bool { return !slices.Contains(legs, fmt.Sprintf("%s-%d", whole, h)) })
}

// readRows reads rows.txt the way runcheck does: "<key> <minimum>" lines.
func readRows(file string) (map[string]int, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}

	rows, err := parseRowsText(string(b))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rowsFile, err)
	}

	return rows, nil
}

// checkJSONKept wants every job that runs go test -json to upload the JSON
// files on every run (if: always()), so a green run can be audited.
func checkJSONKept(wf ciWorkflow) []string {
	var out []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		j := wf.Jobs[id]

		var files []string

		for _, st := range j.Steps {
			for _, line := range strings.Split(st.Run, "\n") {
				if m := teeLine.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
					files = append(files, m[2])
				}
			}
		}

		for _, f := range files {
			if !slices.ContainsFunc(j.Steps, func(st ciStep) bool { return uploadsAlways(st, f) }) {
				out = append(out, fmt.Sprintf("%s: job %q writes %s but no upload-artifact step with if: always() keeps it",
					id, j.Name, f))
			}
		}
	}

	return out
}

func uploadsAlways(st ciStep, file string) bool {
	if !strings.HasPrefix(st.Uses, "actions/upload-artifact") || strings.Trim(st.If, "${} ") != "always()" {
		return false
	}

	for _, p := range strings.Split(fmt.Sprint(st.With["path"]), "\n") {
		p = strings.TrimSpace(p)
		if !strings.HasPrefix(p, "${{ runner.temp }}/") {
			continue
		}

		if ok, _ := path.Match(strings.TrimPrefix(p, "${{ runner.temp }}/"), file); ok {
			return true
		}
	}

	return false
}

// checkShells wants no shell override and no defaults in the workflow, so
// every run step runs under bash -e and a failing line fails it.
func checkShells(wf ciWorkflow) []string {
	var out []string

	if wf.Defaults != nil {
		out = append(out, "the workflow must not set defaults (a run shell without -e lets failing lines pass)")
	}

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		j := wf.Jobs[id]
		if j.Defaults != nil {
			out = append(out, fmt.Sprintf("%s: job %q must not set defaults", id, j.Name))
		}

		for _, st := range j.Steps {
			if st.Shell != "" {
				out = append(out, fmt.Sprintf("%s: step %q must use the default shell (bash -e), got %s", id, st.Name, st.Shell))
			}
		}
	}

	return out
}

var (
	// jobConditions are the job conditions the workflow may use: none, the
	// gates' !cancelled(), a classifier output that is not false, or the
	// nightly events. Anything else (if: false, say) can switch a job off.
	jobConditions = []*regexp.Regexp{
		regexp.MustCompile(`^$`),
		regexp.MustCompile(`^\$\{\{ !cancelled\(\) \}\}$`),
		regexp.MustCompile(`^\$\{\{ !cancelled\(\) && needs\.changes\.outputs\.[a-z_]+ != 'false' \}\}$`),
		regexp.MustCompile(`^\$\{\{ !cancelled\(\) && \(needs\.changes\.outputs\.[a-z_]+ != 'false'` +
			`( \|\| needs\.changes\.outputs\.[a-z_]+ != 'false')+\) \}\}$`),
		regexp.MustCompile(`^\$\{\{ !cancelled\(\) && \(github\.event\.schedule == '0 3 \* \* \*' \|\| ` +
			`github\.event_name == 'workflow_dispatch'\) \}\}$`),
	}
	// execFlag matches go test -exec: go test -exec true runs no test.
	execFlag = regexp.MustCompile(`go( -C \S+)? test [^|\n]*-exec\b`)
	// checkStep matches a step that runs a check.
	checkStep = regexp.MustCompile(`go (test|vet|generate|mod tidy)\b|golangci-lint"? run|internal/servetest/runcheck`)
)

// checkConditions wants every job to run on one of jobConditions, and
// every step that runs a check to run on every run of its job (or on named
// legs of its matrix), so no condition switches a check off.
func checkConditions(wf ciWorkflow) []string {
	var out []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		j := wf.Jobs[id]

		// The Go cache job fills the cache of development and checks nothing.
		onlyCache := j.Name == goCacheJobName && j.If == "${{ "+saveCondition+" }}"

		if id != missedJob && !onlyCache && !slices.ContainsFunc(jobConditions, func(re *regexp.Regexp) bool { return re.MatchString(strings.TrimSpace(j.If)) }) {
			out = append(out, fmt.Sprintf("%s: job %q runs only if %q; a job runs always, on a classifier output, or nightly", id, j.Name, j.If))
		}

		for _, st := range j.Steps {
			if !onlyCache && execFlag.MatchString(st.Run) {
				out = append(out, fmt.Sprintf("%s: step %q runs go test with -exec, which can leave the tests out", id, st.Name))
			}

			if checkStep.MatchString(st.Run) && !runsOnEveryPR(j, st) {
				out = append(out, fmt.Sprintf("%s: step %q runs a check only if %q; it must run on every run of its job, "+
					"or on named legs of its matrix", id, st.Name, st.If))
			}
		}
	}

	return out
}
