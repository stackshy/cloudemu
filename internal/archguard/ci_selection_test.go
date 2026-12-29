package archguard

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// What selectCases wants of the jobs of codeJobs.
const (
	runAll      = "all"      // each of them runs
	runNoCode   = "none"     // none runs
	runForALeg  = "build"    // only Build, because a leg runs its binary
	runData     = "data"     // Build and Lint: the code reads what changed, and no Go file did
	runGo       = "go"       // Race too
	runCompat   = "compat"   // Build, Lint and Compat matrix
	selectFails = "no-graph" // the selection cannot tell: each of them runs
)

// wantedJobs are the jobs of codeJobs that a selectCase wants.
func wantedJobs(want string) []string {
	return map[string][]string{
		runAll: codeJobs(), selectFails: codeJobs(), runForALeg: {buildJobName}, runData: {buildJobName, lintJobName},
		runGo: {buildJobName, lintJobName, raceJobName}, runCompat: {buildJobName, lintJobName, compatJobName},
	}[want]
}

// codeJobs are the jobs a change of only text leaves out.
func codeJobs() []string {
	return []string{buildJobName, releaseJobName, raceJobName, compatJobName, "Lint"}
}

// selectCase is a pull request to development, or its commit in the merge queue
// with that event: the files it writes, "" for a deleted one, and which of codeJobs
// run.
type selectCase struct {
	event string
	files map[string]string
	want  string
	tests []string // packages the Test job runs, beside others
}

const embedsPage = "package pages\n\nimport _ \"embed\"\n\n//go:embed guide.md\nvar guide string\n"

// selectionTree is a small repository with a package of each kind the
// selection tells apart.
func selectionTree() map[string]string {
	files := map[string]string{
		"go.mod":                             "module github.com/stackshy/cloudemu/v2\n\ngo 1.25.0\n",
		"cmd/cloudemu/main.go":               "package main\n\nfunc main() {}\n",
		"internal/archguard/x_test.go":       "package archguard\n",
		"providers/aws/s3/s3.go":             "package s3\n",
		"providers/aws/s3/s3_test.go":        "package s3\n",
		"services/pages/pages.go":            embedsPage,
		"services/pages/guide.md":            "# guide",
		"services/pages/pages_test.go":       "package pages\n",
		"docs/services.md":                   "# services",
		"services/windows/pages_windows.go":  strings.Replace(embedsPage, "package pages", "package windows", 1),
		"services/windows/windows.go":        "package windows\n",
		"services/windows/guide.md":          "# guide",
		"docs/architecture.md":               "# architecture",
		"docs/old.md":                        "# old\n\nthe same text in both places\n",
		"docs/compat/README.md":              "# compat",
		"docs/coverage/nongoals/s3.md":       "# s3",
		"internal/servetest/testdata/bad.md": "# bad",
		"AGENTS.md":                          "# agents",
		"README.md":                          "# readme\n\ndocker run --rm cloudemu\n",
	}

	for _, m := range []string{"dockerengine", "realengine", "server", "terraform", "testcontainers"} {
		files["contrib/"+m+"/go.mod"] = "module github.com/stackshy/cloudemu/v2/contrib/" + m + "\n\ngo 1.25.0\n"
		files["contrib/"+m+"/x.go"] = "package x\n"
		files["contrib/"+m+"/README.md"] = "# " + m
	}

	return files
}

func selectCases() map[string]selectCase {
	const text = "# changed"

	return map[string]selectCase{
		"text":                {files: map[string]string{"docs/architecture.md": text, "AGENTS.md": text}, want: runNoCode},
		"new-text":            {files: map[string]string{"docs/architecture.md": text, "services/new/NOTES.md": text}, want: runNoCode},
		"docker-command":      {files: map[string]string{"README.md": "docker run --rm cloudemu serve"}, want: runForALeg},
		"engines-page":        {files: map[string]string{"contrib/server/README.md": "docker run --rm cloudemu"}, want: runForALeg},
		"text-and-go":         {files: map[string]string{"docs/architecture.md": text, "providers/aws/s3/s3.go": "package s3 // changed\n"}, want: runGo},
		"text-and-go-test":    {files: map[string]string{"docs/architecture.md": text, "providers/aws/s3/s3_test.go": "package s3 // changed\n"}, want: runGo},
		"embedded":            {files: map[string]string{"docs/architecture.md": text, "services/pages/guide.md": text}, want: runData},
		"embedded-on-windows": {files: map[string]string{"docs/architecture.md": text, "services/windows/guide.md": text}, want: runData},
		"compat":              {files: map[string]string{"docs/compat/README.md": text}, want: runCompat},
		"coverage":            {files: map[string]string{"docs/coverage/nongoals/s3.md": text}, want: runData},
		"testdata":            {files: map[string]string{"internal/servetest/testdata/bad.md": text}, want: runData},
		// One page alone, with nothing beside it that would run the tests.
		"only-a-read-page":     {files: map[string]string{"docs/services.md": text}, want: runNoCode, tests: []string{"./internal/coveragegen", "./internal/archguard"}},
		"only-a-deleted-page":  {files: map[string]string{"docs/old.md": ""}, want: runData, tests: []string{"./internal/coveragegen", "./internal/archguard"}},
		"only-an-embedded-row": {files: map[string]string{"services/pages/guide.md": text}, want: runData, tests: []string{"./services/pages"}},
		"docker-lines-removed": {files: map[string]string{"README.md": "# readme"}, want: runForALeg, tests: []string{"./internal/archguard"}},
		"only-a-module-page":   {files: map[string]string{"contrib/testcontainers/README.md": text}, want: runNoCode, tests: []string{"./internal/archguard"}},
		"only-a-picture":       {files: map[string]string{"docs/flow.svg": text}, want: runNoCode},
		"deleted":              {files: map[string]string{"docs/architecture.md": text, "docs/old.md": ""}, want: runData},
		"renamed": {files: map[string]string{"docs/architecture.md": text, "docs/old.md": "",
			"docs/new.md": "# old\n\nthe same text in both places\n"}, want: runData},
		"workflow": {files: map[string]string{"docs/architecture.md": text, ".github/workflows/ci.yml": "x"}, want: runAll},
		"go-mod":   {files: map[string]string{"docs/architecture.md": text, "go.mod": "module github.com/stackshy/cloudemu/v2\n\ngo 1.25.1\n"}, want: runAll},
		"rules":    {files: map[string]string{"internal/archguard/RULES.md": text}, want: runData},
		"fails":    {files: map[string]string{"docs/architecture.md": text}, want: selectFails},
	}
}

// buildSelection builds the program of the selection step.
func buildSelection(t *testing.T) string {
	t.Helper()

	bin := filepath.Join(t.TempDir(), "ciselect")

	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./internal/ciselect") //nolint:gosec // a fixed package
	cmd.Dir = repo(t).root

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build ciselect: %v\n%s", err, out)
	}

	return bin
}

// checkSelectedJobs runs the classifier and the selection on every selectCase
// and compares which of codeJobs run. Test runs on each: the text is read there.
func checkSelectedJobs(t *testing.T, wf ciWorkflow, selection string) []string {
	t.Helper()

	var out []string

	for name, c := range selectCases() {
		on, tests := jobsOf(t, wf, selection, c)

		for _, pkg := range c.tests {
			if !slices.Contains(strings.Fields(tests), pkg) {
				out = append(out, fmt.Sprintf("a pull request with the change %q does not test %s, only %s", name, pkg, tests))
			}
		}

		for _, job := range codeJobs() {
			if want := slices.Contains(wantedJobs(c.want), job); on[job] != want {
				out = append(out, fmt.Sprintf("a pull request with the change %q runs %s: %v, want %v", name, job, on[job], want))
			}
		}

		for _, job := range []string{testLegName, checksJobName, formatJobName} {
			if !on[job] {
				out = append(out, fmt.Sprintf("a pull request with the change %q does not run %s", name, job))
			}
		}

		if c.want == runForALeg && (!on[realUserLegName] || !on[realUserImageName]) {
			out = append(out, fmt.Sprintf("a pull request with the change %q does not run the documented commands", name))
		}
	}

	slices.Sort(out)

	return out
}

// jobsOf returns the jobs a pull request to development with the change runs, or
// the merge queue,
// and the packages it tests.
func jobsOf(t *testing.T, wf ciWorkflow, selection string, c selectCase) (jobs map[string]bool, tests string) {
	t.Helper()

	event := cmp.Or(c.event, "pull_request")
	dir, ids := gitRepo(t, selectionTree(), c.files)
	_, st := runStepOf(t, wf, changesJobName, classifierStep)
	steps := map[string]map[string]string{"classify": classify(t, st, dir, event, ids[0], ids[1])}

	base := ids[0]
	if c.want == selectFails {
		base = strings.Repeat("0", len(base))
	}

	// The selection runs only when the classifier says root.
	if steps["classify"]["root"] != "true" {
		return runningJobs(wf, steps), ""
	}

	output := filepath.Join(t.TempDir(), "output")

	cmd := exec.CommandContext(t.Context(), selection, "-base", base, "-head", ids[1]) //nolint:gosec // built by buildSelection
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GITHUB_OUTPUT="+output, "GITHUB_STEP_SUMMARY=", "GITHUB_REF=", "GITHUB_EVENT_NAME="+event, "GOFLAGS=-mod=mod", "GOWORK=off")

	if log, err := cmd.CombinedOutput(); (err != nil) != (c.want == selectFails) {
		t.Fatalf("ciselect: %v\n%s", err, log)
	}

	// A selection that failed wrote nothing.
	if b, err := os.ReadFile(output); err == nil {
		steps["select"] = outputLines(string(b))
	}

	return runningJobs(wf, steps), steps["select"]["tests"]
}

// outputLines parses a GITHUB_OUTPUT file.
func outputLines(text string) map[string]string {
	out := map[string]string{}

	for line := range strings.Lines(text) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = v
		}
	}

	return out
}

var stepOutput = regexp.MustCompile(`steps\.(\w+)\.outputs\.(\w+)`)

// runningJobs evaluates the outputs of the changes job from the outputs of its
// steps, and then the condition of every job: one that names classifier outputs
// runs unless each of them is false.
func runningJobs(wf ciWorkflow, steps map[string]map[string]string) map[string]bool {
	outputs := map[string]string{}

	for name, expr := range wf.Jobs[jobByName(wf, changesJobName)].Outputs {
		// a || b: the first that is not empty.
		for _, m := range stepOutput.FindAllStringSubmatch(expr, -1) {
			if v := steps[m[1]][m[2]]; v != "" {
				outputs[name] = v

				break
			}
		}
	}

	on := map[string]bool{}

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		names := classifierOutput.FindAllStringSubmatch(wf.Jobs[id].If, -1)
		on[wf.Jobs[id].Name] = len(names) == 0 || slices.ContainsFunc(names, func(m []string) bool { return outputs[m[1]] != "false" })
	}

	return on
}

// TestSelectedJobsCatches proves the guard on wrong skips.
func TestSelectedJobsCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)
	selection := buildSelection(t)

	for name, tc := range map[string]struct {
		job    string
		mutate func(j *ciJob)
		want   string
	}{
		"build-skipped-for-a-leg": {buildJobName, func(j *ciJob) { j.If = strings.Replace(j.If, "binary", "race", 1) }, `"docker-command" runs Build: false`},
		"race-always":             {raceJobName, func(j *ciJob) { j.If = gateIf }, `"text" runs ` + raceJobName + ": true"},
		"tests-skip-on-text":      {testLegName, func(j *ciJob) { j.If = strings.Replace(j.If, "root", "program", 1) }, `"text" does not run ` + testLegName},
		"pages-not-selected": {changesJobName, func(j *ciJob) {
			editRunSteps(j, classifierStep, func(st *ciStep) { st.Run = strings.Replace(st.Run, "*.md) root=true ;;", "*.md) ;;", 1) })
		}, `"only-a-read-page" does not run ` + testLegName},
		"skip-without-an-answer": {changesJobName, func(j *ciJob) {
			j.Outputs["program"] = "${{ steps.select.outputs.program || steps.classify.outputs.contrib_npm }}"
			j.Outputs["binary"] = "${{ steps.select.outputs.realuser || steps.classify.outputs.root }}"
		}, `"text-and-go-test" runs Build: false`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wf := readCI(t, path)
			editJob(&wf, tc.job, tc.mutate)

			if p := checkSelectedJobs(t, wf, selection); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
