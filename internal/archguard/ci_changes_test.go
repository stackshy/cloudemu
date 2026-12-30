package archguard

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// classifierStep is in the script of the classifier step only.
const classifierStep = "race_shards()"

// classifyCase is one changed file and what the classifier must say.
type classifyCase struct {
	path, content string
	root          string // the root output: true runs every root job
}

// classifyCases are the paths the guards, generators and real-user steps
// read: each one runs the root jobs. So does every other file: the guards run on
// each pull request, and the selection after the classifier leaves the rest out.
func classifyCases() []classifyCase {
	cases := []classifyCase{
		{path: "docs/compat/aws/s3.json", content: "{}", root: "true"},
		{path: "docs/coverage/aws/s3.md", content: "# s3", root: "true"},
		{path: "internal/servetest/testdata/issues/valid.md", content: "x", root: "true"},
		{path: "internal/servetest/runcheck/rows.txt", content: "x 1", root: "true"},
		{path: "docs/architecture.md", content: "x", root: "true"},
		{path: "internal/archguard/RULES.md", content: "x", root: "true"},
		{path: "AGENTS.md", content: "x", root: "true"},
		{path: "README.md", content: "docker run --rm cloudemu", root: "true"},
		{path: "contrib/server/README.md", content: "docker run x", root: "true"},
		{path: "docs/run-in-docker.md", content: "docker run -p 4566:4566 cloudemu", root: "true"},
		{path: "contrib/terraform/fixtures/core-services/main.tf", content: "x", root: "true"},
		{path: ".github/workflows/ci.yml", content: "x", root: "true"},
		{path: "cmd/cloudemu/main.go", content: "package main", root: "true"},
		{path: "docs/examples/main.go", content: "package main", root: "true"},
		{path: "docs/guide.md", content: "no container here", root: "true"},
		{path: "docs/services.md", content: "read by a test", root: "true"},
		{path: "contrib/testcontainers/README.md", content: "x", root: "true"},
		{path: "contrib/testcontainers/testdata/x.txt", content: "x", root: "true"},
		{path: "LICENSE", content: "x", root: "true"},
		{path: "docs/img/flow.png", content: "x", root: "true"},
		{path: "contrib/testcontainers/module.go", content: "package testcontainers", root: "true"},
		{path: "contrib/dockerengine/x.go", content: "package x", root: "true"},
		{path: "contrib/realengine/x.go", content: "package x", root: "true"},
		{path: "contrib/server/x.go", content: "package x", root: "true"},
	}

	// Every module the archguard guards scan runs them when it changes.
	for _, m := range scannedModules {
		cases = append(cases, classifyCase{path: m + "/scanned_by_guards.go", content: "package x", root: "true"})
	}

	return cases
}

// TestGuardChangesClassifier runs the classifier step of the changes job
// on a pull request that changes one file, for each case of classifyCases,
// and on a push, and checks its outputs: a change to generated docs, test
// inputs, a guard-scanned module or any page runs the root jobs, and only a
// contrib module without root inputs skips them. It also
// runs the selection after it on the changes of selectCases and wants of the jobs
// that only build, generate, lint or race the code (codeJobs) exactly those the
// change can break: none for a change of nothing but text that no program is built
// from, Build and Lint for every other, Race for Go code, Compat matrix for what
// it is made of, and all of them for a file that can change any job.
func TestGuardChangesClassifier(t *testing.T) {
	t.Parallel()

	wf := readCI(t, filepath.Join(repo(t).root, ciFile))

	for _, p := range slices.Concat(checkClassifier(t, wf, classifyCases()), checkSelection(wf), checkMissed(wf),
		checkSelectedJobs(t, wf, buildSelection(t))) {
		t.Error(p)
	}
}

// selectedMatrix is a matrix the selection may shorten: its default is the
// whole list.
var selectedMatrix = regexp.MustCompile(`^\$\{\{ fromJSON\(needs\.changes\.outputs\.(?:legs|image_legs|shards|terraform_legs|release_targets) \|\| '(\[[^']*\])'\) \}\}$`)

const (
	selectRun = `go run ./internal/ciselect -base "$BASE_SHA" -head "$HEAD_SHA"`
	// selectIf leaves the selection out, so everything runs, on a push, on the
	// schedule and on a pull request to master.
	selectIf = "(github.event_name == 'merge_group' || github.event_name == 'pull_request' && github.base_ref != 'master') && steps.classify.outputs.root == 'true'"
)

// checkSelection wants the step that picks what a pull request can break to run
// on a pull request to development and in the merge queue, to fail the job when it fails, and
// its outputs to reach the jobs, with the classifier's answer when it did not
// run. An output without one is empty then, which runs everything.
func checkSelection(wf ciWorkflow) []string {
	var out []string

	j := wf.Jobs[jobByName(wf, changesJobName)]

	i := slices.IndexFunc(j.Steps, func(st ciStep) bool { return strings.Contains(st.Run, "internal/ciselect -base") })
	if i < 0 {
		return []string{"no step of the changes job runs internal/ciselect -base"}
	}

	if st := j.Steps[i]; strings.TrimSpace(st.Run) != selectRun || st.If != selectIf || truthy(st.ContinueOnError) ||
		st.Env["BASE_SHA"] != queueBase+"github.event.pull_request.base.sha }}" || st.Env["HEAD_SHA"] != "${{ github.event.pull_request.head.sha || github.sha }}" {
		out = append(out, fmt.Sprintf("the selection must run %q if %s, got %+v", selectRun, selectIf, st))
	}

	want := map[string]string{"root": "${{ steps.tested.outputs.root || steps.classify.outputs.root }}",
		"caches":      "${{ steps.tested.outputs.caches }}",
		"lint":        "${{ steps.tested.outputs.lint || steps.select.outputs.program || steps.classify.outputs.root }}",
		"image_build": "${{ steps.tested.outputs.image_build || steps.select.outputs.image || steps.classify.outputs.root }}",
		"race_shards": "${{ steps.tested.outputs.race_shards || steps.select.outputs.race_shards || steps.classify.outputs.race_shards }}"}

	for _, name := range []string{"realuser", "race", "program", "binary", "release", "compat", "contrib_compile", "image"} {
		want[name] = "${{ steps.tested.outputs." + name + " || steps.select.outputs." + name + " || steps.classify.outputs.root }}"
	}

	for _, name := range []string{"tests", "clouds", "shards", "legs", "image_legs", "race_subset", "skip_tests", "skip_rows", "skip_fixtures",
		"release_targets"} {
		want[name] = "${{ steps.tested.outputs." + name + " || steps.select.outputs." + name + " }}"
	}

	for _, name := range contribGateJobs() {
		want[name] = "${{ steps.tested.outputs." + name + " || steps.select.outputs." + name + " || steps.classify.outputs." + name + " }}"
	}

	want["terraform_legs"] = "${{ steps.tested.outputs.terraform_legs || steps.select.outputs.terraform_legs }}"
	want["contrib_terraform"] = "${{ steps.tested.outputs.contrib_terraform || steps.select.outputs.contrib_terraform || steps.classify.outputs.contrib_terraform }}"

	for _, name := range slices.Sorted(maps.Keys(want)) {
		if j.Outputs[name] != want[name] {
			out = append(out, fmt.Sprintf("the output %s of the changes job must be %s, got %q", name, want[name], j.Outputs[name]))
		}
	}

	return out
}

const (
	missedJob = "missed"
	missedIf  = "${{ !cancelled() && github.event_name != 'pull_request' && github.ref == 'refs/heads/development' && " +
		"(contains(needs.*.result, 'failure') || contains(needs.*.result, 'cancelled')) }}"
)

// checkMissed wants the job that names what the selection missed to look at
// every other job, to read only, and to be needed by nobody, so that it can't
// change a result.
func checkMissed(wf ciWorkflow) []string {
	j, ok := wf.Jobs[missedJob]
	if !ok {
		return []string{"no job names what the selection missed"}
	}

	var out []string

	if j.If != missedIf {
		out = append(out, fmt.Sprintf("the job %s must run on a red run of development, if: %s, got %q", missedJob, missedIf, j.If))
	}

	if want := map[string]string{"contents": "read", "actions": "read"}; !maps.Equal(j.Permissions, want) {
		out = append(out, fmt.Sprintf("the job %s must have the permissions %v, got %v", missedJob, want, j.Permissions))
	}

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		if id != missedJob && !slices.Contains(j.Needs, id) {
			out = append(out, fmt.Sprintf("the job %s must need %s, or it does not see it red", missedJob, id))
		}

		if slices.Contains(wf.Jobs[id].Needs, missedJob) {
			out = append(out, fmt.Sprintf("%s needs the job %s, which only reports", id, missedJob))
		}
	}

	return out
}

// TestMissedCatches proves checkMissed on breaks of the workflow.
func TestMissedCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	for name, tc := range map[string]struct {
		job    string
		mutate func(j *ciJob)
		want   string
	}{
		"gone-blind":   {"Missed by the selection", func(j *ciJob) { j.Needs = j.Needs[1:] }, "must need"},
		"may-write":    {"Missed by the selection", func(j *ciJob) { j.Permissions["actions"] = "write" }, "permissions"},
		"never-runs":   {"Missed by the selection", func(j *ciJob) { j.If = "false" }, "red run of development"},
		"gate-uses-it": {"Test", func(j *ciJob) { j.Needs = append(j.Needs, missedJob) }, "only reports"},
	} {
		t.Run(name, func(t *testing.T) {
			wf := readCI(t, path)
			editJob(&wf, tc.job, tc.mutate)

			if p := checkMissed(wf); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}

// TestSelectionCatches proves checkSelection on breaks of the workflow.
func TestSelectionCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	for name, tc := range map[string]struct {
		mutate func(j *ciJob)
		want   string
	}{
		"also-to-master": {func(j *ciJob) {
			editRunSteps(j, "ciselect", func(st *ciStep) { st.If = "github.event_name == 'pull_request'" })
		}, "the selection must run"},
		"failure-ignored": {func(j *ciJob) {
			editRunSteps(j, "ciselect", func(st *ciStep) { st.Run += " || true" })
		}, "the selection must run"},
		"legs-fixed": {func(j *ciJob) { j.Outputs["legs"] = `["aws"]` }, "the output legs"},
		"rows-left-out-by-default": {func(j *ciJob) {
			j.Outputs["skip_rows"] = "${{ steps.select.outputs.skip_rows || '^TestServeStateRoundTrip$' }}"
		}, "the output skip_rows"},
		"skip-by-default": {func(j *ciJob) { j.Outputs["realuser"] = "${{ steps.select.outputs.realuser || 'false' }}" }, "the output realuser"},
	} {
		t.Run(name, func(t *testing.T) {
			wf := readCI(t, path)
			editJob(&wf, changesJobName, tc.mutate)

			if p := checkSelection(wf); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}

func checkClassifier(t *testing.T, wf ciWorkflow, cases []classifyCase) []string {
	t.Helper()

	_, st := runStepOf(t, wf, changesJobName, classifierStep)

	var out []string

	for _, c := range cases {
		dir, ids := gitRepo(t, map[string]string{"base.txt": "base"}, map[string]string{c.path: c.content})
		got := classify(t, st, dir, "pull_request", ids[0], ids[1])

		if got["root"] != c.root {
			out = append(out, fmt.Sprintf("a pull request that changes %s gives root=%s, want %s", c.path, got["root"], c.root))
		}
	}

	// A file that moves out of the module changes the place it left.
	const moved = "package x // the same in both commits"

	dir, ids := gitRepo(t, map[string]string{"providers/aws/s3/notes_test.go": moved}, map[string]string{
		"providers/aws/s3/notes_test.go": "", "contrib/testcontainers/notes.go": moved,
	})
	if got := classify(t, st, dir, "pull_request", ids[0], ids[1]); got["root"] != "true" {
		out = append(out, fmt.Sprintf("a pull request that moves a Go file to contrib/testcontainers gives root=%s, want true", got["root"]))
	}

	dir, ids = gitRepo(t, map[string]string{"base.txt": "base"}, map[string]string{"contrib/testcontainers/x.go": "x"})
	st.Env = map[string]string{"BASE_REF": "master"}
	if got := classify(t, st, dir, "pull_request", ids[0], ids[1]); got["root"] != "true" || got["contrib_server"] != "true" {
		out = append(out, fmt.Sprintf("a pull request to master with only a change of contrib/testcontainers gives %v, want everything", got))
	}

	st.Env = nil
	if got := classify(t, st, dir, "push", ids[0], ids[1]); got["root"] != "true" || got["code"] != "true" {
		out = append(out, fmt.Sprintf("a push gives %v, want root=true and code=true", got))
	}

	return out
}

// classify runs the classifier step and returns its outputs.
func classify(t *testing.T, st ciStep, dir, event, base, head string) map[string]string {
	t.Helper()

	output := filepath.Join(t.TempDir(), "output")

	r := stepRun{
		script: st.Run,
		exprs: map[string]string{
			"github.event_name": event, "github.event.pull_request.base.sha": base, "github.event.pull_request.head.sha": head,
		},
		dir: dir,
		env: map[string]string{"GITHUB_OUTPUT": output, "BASE_SHA": base, "HEAD_SHA": head, "BASE_REF": baseRef(st), "AFTERNOON": afternoonOf(st)},
	}.run(t)
	if r.code != 0 {
		t.Fatalf("the classifier fails: %s", r.output)
	}

	b, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}

	return outputLines(string(b))
}

// baseRef is the branch classify merges into: the BASE_REF a caller set, or
// development in place of the expression of ci.yml.
func baseRef(st ciStep) string {
	if ref := st.Env["BASE_REF"]; ref != "" && !strings.Contains(ref, "{{") {
		return ref
	}

	return "development"
}

// afternoonOf is what a caller of classify set, not the expression of ci.yml.
func afternoonOf(st ciStep) string {
	if v := st.Env["AFTERNOON"]; !strings.Contains(v, "{{") {
		return v
	}

	return "false"
}

// leaveOut is a classifier that gives files matching pattern no root job, as a
// list of files did before.
func leaveOut(st *ciStep, pattern string) {
	const every = "          # Which jobs run is decided"

	st.Run = strings.Replace(st.Run, strings.TrimSpace(every),
		"if ! echo \"$files\" | grep -qvE '"+pattern+"'; then emit false true testcontainers; exit 0; fi\n"+strings.TrimSpace(every), 1)
}

// TestChangesClassifierCatches proves the classifier guard on a list of files
// that takes a change out: a contrib module, a page or a test input for which no
// guard ran.
func TestChangesClassifierCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	for name, tc := range map[string]struct {
		pattern, want string
		renames       bool
	}{
		"module-skips-guards":         {pattern: "^contrib/testcontainers/", want: "contrib/testcontainers/module.go gives root=false"},
		"terraform-only-skips-guards": {pattern: "^contrib/terraform/", want: "contrib/terraform/scanned_by_guards.go gives root=false"},
		"engines-skip-guards":         {pattern: "^contrib/(server|realengine|dockerengine)/", want: "contrib/server/x.go gives root=false"},
		"test-inputs-skipped":         {pattern: "/testdata/", want: "contrib/testcontainers/testdata/x.txt gives root=false"},
		"renames-followed":            {pattern: "^contrib/testcontainers/", want: "moves a Go file to contrib/testcontainers gives root=false", renames: true},
		"docs-skipped":                {pattern: "^docs/", want: "docs/compat/aws/s3.json gives root=false"},
		"pages-skipped":               {pattern: "\\.md$", want: "docs/services.md gives root=false"},
	} {
		t.Run(name, func(t *testing.T) {
			wf := readCI(t, path)
			editJob(&wf, changesJobName, func(j *ciJob) {
				editRunSteps(j, classifierStep, func(st *ciStep) {
					leaveOut(st, tc.pattern)

					if tc.renames {
						st.Run = strings.ReplaceAll(st.Run, "--no-renames ", "")
					}
				})
			})

			if p := checkClassifier(t, wf, classifyCases()); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
