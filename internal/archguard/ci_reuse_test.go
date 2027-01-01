package archguard

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	testedRun = `go run ./internal/ciselect -tested "$HEAD_SHA" -before "$BEFORE_SHA"`
	// testedIf never holds in the merge queue, which asks in the selection, at night,
	// nor on a pull request to development.
	testedIf         = "github.event_name == 'push' || github.event.schedule == '" + afternoon + "' || github.event_name == 'pull_request' && github.base_ref == 'master'"
	pushGroup        = "${{ github.event_name == 'push' && github.sha || '' }}"
	releaseFilesStep = "a release that tests the files of its head"
	treeRaceShards   = 10
)

// checksOfEveryRun are the jobs that run on every event but the queue's own
// exceptions: the classifier, the checks of the whole tree and the gates.
func checksOfEveryRun() []string {
	return []string{changesJobName, checksJobName, formatJobName, "Test", realUserGateName, terraformGateName}
}

// cacheJobs are the jobs that save the caches every pull request starts from. They
// run on a push to development unless a run did it a short time ago.
func cacheJobs() []string { return []string{goCacheJobName, lintJobName} }

// fullCacheJobs save a cache that only few pull requests restore, in the full runs.
func fullCacheJobs() []string {
	return []string{imageJobName, enginesJobName, terraformLegName, "Contrib (server)"}
}

// TestGuardReuseNeedsAGreenFullRun keeps the only way to leave a test out on
// development and on master: the step of the classifier job that knows what ran
// before. A push to development runs the guards and, unless a run before it just did,
// the jobs that save its caches, because its pull request ran the tests of the change.
// A pull request to master, a push to master and the full run of the afternoon run
// every job without a green full run of the same files. With one, the pull request to
// master races the whole tree, and the two others do the checks of the whole tree
// alone.
func TestGuardReuseNeedsAGreenFullRun(t *testing.T) {
	t.Parallel()

	for _, p := range checkReuse(t, readCI(t, filepath.Join(repo(t).root, ciFile)), buildSelection(t)) {
		t.Error(p)
	}
}

func checkReuse(t *testing.T, wf ciWorkflow, selection string) []string {
	t.Helper()

	var out []string

	j := wf.Jobs[jobByName(wf, changesJobName)]

	i := slices.IndexFunc(j.Steps, func(st ciStep) bool { return strings.Contains(st.Run, "-tested") })
	if i < 0 {
		return []string{"no step of the changes job looks for a green run"}
	}

	if st := j.Steps[i]; st.ID != "tested" || strings.TrimSpace(st.Run) != testedRun || st.If != testedIf || truthy(st.ContinueOnError) ||
		st.Env["HEAD_SHA"] != "${{ github.event.pull_request.head.sha || github.sha }}" || st.Env["BEFORE_SHA"] != "${{ github.event.before }}" {
		out = append(out, fmt.Sprintf("the step must run %q if %s on the head of the pull request or the pushed commit, got %+v", testedRun, testedIf, st))
	}

	if want := map[string]string{"contents": "read", "actions": "read"}; !maps.Equal(j.Permissions, want) {
		out = append(out, fmt.Sprintf("%q must have the permissions %v, got %v", changesJobName, want, j.Permissions))
	}

	if !slices.ContainsFunc(j.Steps, func(st ciStep) bool {
		return st.Name == releaseFilesStep && st.If == "steps.tested.outputs.same == 'true'" && strings.HasPrefix(st.Run, "echo ")
	}) {
		out = append(out, fmt.Sprintf("the step %q must run only when the files are the same", releaseFilesStep))
	}

	if !strings.HasSuffix(wf.Concurrency["group"], pushGroup) {
		out = append(out, fmt.Sprintf("each push needs a group of its own, ending in %s, or the next one stops a run that tests what no other does, got %q",
			pushGroup, wf.Concurrency["group"]))
	}

	for _, c := range reuseCases() {
		out = append(out, c.check(t, wf, selection)...)
	}

	return append(out, checkCachesSaved(wf)...)
}

// reuseCase is an event, with or without a green full run of its files.
type reuseCase struct {
	event, ref, base string
	green            bool
	cached           bool     // a push a moment ago saves the caches
	jobs             []string // that run beside checksOfEveryRun, nil for every job
}

func reuseCases() []reuseCase {
	var out []reuseCase

	for _, green := range []bool{false, true} {
		jobs := map[string][]string{"release": {raceJobName, lintJobName}, "master": {lintJobName}, "schedule": {goCacheJobName}}
		if !green {
			jobs = map[string][]string{}
		}

		out = append(
			out,
			reuseCase{event: "push", ref: "refs/heads/development", green: green, jobs: append(cacheJobs(), testLegName)},
			reuseCase{event: "push", ref: "refs/heads/development", green: green, cached: true, jobs: []string{testLegName}},
			reuseCase{event: "pull_request", base: "master", green: green, jobs: jobs["release"]},
			reuseCase{event: "push", ref: "refs/heads/master", green: green, jobs: jobs["master"]},
			reuseCase{event: "schedule", ref: "refs/heads/development", green: green, jobs: jobs["schedule"]},
		)
	}

	return out
}

// check runs the classifier and the step with an API that knows a green run, or
// none, and compares the jobs that run.
func (c reuseCase) check(t *testing.T, wf ciWorkflow, selection string) []string {
	t.Helper()

	dir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir

		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		}

		return strings.TrimSpace(string(b))
	}

	// master, and a merge of development into it with the files of development.
	git("init", "-q", "-b", "master")
	git("commit", "-q", "--allow-empty", "-m", "base")
	base := git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "development")

	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte("package x\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	git("add", "x.go")
	git("commit", "-q", "-m", "change")
	head := git("rev-parse", "HEAD")

	commit := head
	if c.base == "master" || c.ref == "refs/heads/master" {
		git("checkout", "-q", "master")
		git("merge", "-q", "--no-ff", "-m", "release", "development")
		commit = git("rev-parse", "HEAD")
	}

	_, st := runStepOf(t, wf, changesJobName, classifierStep)
	st.Env = map[string]string{"BASE_REF": c.base}
	steps := map[string]map[string]string{"classify": classify(t, st, dir, c.event, base, head)}

	asked := commit
	if c.event == "pull_request" {
		asked = head
	}

	output := filepath.Join(t.TempDir(), "output")

	r := stepRun{script: shellQuote(selection) + ` -tested "$HEAD_SHA" -before "$BEFORE_SHA"`, dir: dir, tools: map[string]string{"gh": fakeRuns(wf, c.green, c.cached, head)},
		env: map[string]string{"HEAD_SHA": asked, "BEFORE_SHA": base, "GITHUB_OUTPUT": output, "GITHUB_STEP_SUMMARY": "", "GITHUB_REPOSITORY": "o/r",
			"GITHUB_RUN_ID": "99", "GITHUB_EVENT_NAME": c.event, "GITHUB_REF": c.ref, "GITHUB_BASE_REF": c.base}}.run(t)
	if r.code != 0 {
		t.Fatalf("ciselect -tested: %s", r.output)
	}

	b, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}

	steps["tested"] = outputLines(string(b))
	on := runningJobs(wf, steps)

	var out []string

	for name, runs := range on {
		// These have conditions of their own, which name no classifier output.
		if name == nightlyJobName || name == missedJobName {
			continue
		}

		// Its condition also names development.
		if name == goCacheJobName && c.ref != "refs/heads/development" {
			continue
		}

		if want := c.jobs == nil || slices.Contains(c.jobs, name) || slices.Contains(checksOfEveryRun(), name); runs != want {
			out = append(out, fmt.Sprintf("a %s of %s%s with a green full run: %v, runs %s: %v, want %v (new caches: %v)",
				c.event, c.ref, c.base, c.green, name, runs, want, c.cached))
		}
	}

	return out
}

// fakeRuns is a gh that knows a green full run and one of the release pull
// request on commit, with every job of the workflow, or no run at all. With cached
// it also knows a push before this one that still saves the caches.
func fakeRuns(wf ciWorkflow, green, cached bool, commit string) string {
	saves := `{"workflow_runs":[]}`
	if cached {
		saves = `{"workflow_runs":[{"id":5,"run_number":5,"head_sha":"abc","head_branch":"development","event":"push","status":"in_progress",` +
			`"created_at":"2026-01-02T03:00:00Z","head_repository":{"full_name":"o/r"}}]}`
	}

	saving := `case "$2" in
  */runs/5/jobs?*) echo '{"jobs":[{"name":"Go cache (gobuild)","status":"in_progress","conclusion":null}]}'; exit ;;
  *event=push*) echo ` + shellQuote(saves) + `; exit ;;
  */runs/99) echo '{"id":99,"created_at":"2026-01-02T04:00:00Z"}'; exit ;;
esac
`
	if !green {
		return saving + `echo '{"workflow_runs":[]}'`
	}

	run := func(id int, event, branch string) string {
		return fmt.Sprintf(`{"id":%d,"run_number":%d,"head_sha":%q,"head_branch":%q,"event":%q,"status":"completed","conclusion":"success","head_repository":{"full_name":"o/r"}}`,
			id, id, commit, branch, event)
	}
	full := run(7, "schedule", "development")
	pull := run(8, "pull_request", "development")

	var jobs []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		for _, name := range jobRuns(wf.Jobs[id]) {
			conclusion := "success"
			if slices.Contains(notInTheQueue(), wf.Jobs[id].Name) {
				conclusion = "skipped"
			}

			jobs = append(jobs, fmt.Sprintf(`{"name":%q,"status":"completed","conclusion":%q,"steps":[{"name":%q,"conclusion":"success"}]}`,
				name, conclusion, releaseFilesStep))
		}
	}

	return saving + `case "$2" in
  */jobs?*) echo ` + shellQuote(`{"jobs":[`+strings.Join(jobs, ",")+`]}`) + ` ;;
  *event=schedule*) echo ` + shellQuote(`{"workflow_runs":[`+full+`]}`) + ` ;;
  *event=pull_request*) echo ` + shellQuote(`{"workflow_runs":[`+pull+`]}`) + ` ;;
  */runs/7) echo ` + shellQuote(full) + ` ;;
  */runs/8) echo ` + shellQuote(pull) + ` ;;
  *) echo '{"workflow_runs":[]}' ;;
esac`
}

// jobRuns are the names of a job in a run that left nothing out.
func jobRuns(j ciJob) []string {
	name, _, matrix := strings.Cut(j.Name, "${{")
	if !matrix {
		return []string{j.Name}
	}

	var values []string
	for _, key := range slices.Sorted(maps.Keys(j.Strategy.Matrix)) {
		v := j.Strategy.Matrix[key]
		if fmt.Sprint(v) == raceShardMatrix {
			v = make([]any, treeRaceShards)
			for i := range treeRaceShards {
				v.([]any)[i] = i + 1
			}
		}

		values = append(values, matrixValues(v)...)
	}

	if len(values) == 0 {
		return []string{j.Name}
	}

	out := make([]string, 0, len(values))

	for _, v := range values {
		if strings.Contains(j.Name, "strategy.job-total") {
			v += fmt.Sprintf("/%d", len(values))
		}

		out = append(out, name+v+")")
	}

	return out
}

// TestPushGroupCatches proves the guard on pushes that stop each other.
func TestPushGroupCatches(t *testing.T) {
	t.Parallel()

	wf := readCI(t, filepath.Join(repo(t).root, ciFile))
	wf.Concurrency["group"] = strings.TrimSuffix(wf.Concurrency["group"], pushGroup)

	if p := checkReuse(t, wf, buildSelection(t)); len(p) != 1 || !strings.Contains(p[0], "a group of its own") {
		t.Fatalf("problems = %v, want one about the group", p)
	}
}

// checkCachesSaved wants every job that saves a cache of development among those a
// push or a full run has.
func checkCachesSaved(wf ciWorkflow) []string {
	var out []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		for _, st := range wf.Jobs[id].Steps {
			to, _ := st.With["cache-to"].(string)
			if (strings.HasPrefix(st.Uses, "actions/cache/save@") || strings.HasPrefix(st.Uses, "actions/cache@") || to != "") && !slices.Contains(append(cacheJobs(), fullCacheJobs()...), wf.Jobs[id].Name) {
				out = append(out, fmt.Sprintf("%s: step %q saves a cache: add it to cacheJobs, or to fullCacheJobs when few pull requests restore it", id, st.Name))
			}
		}
	}

	return out
}

// TestReuseNeedsAGreenFullRunCatches proves the guard on breaks of the workflow.
func TestReuseNeedsAGreenFullRunCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)
	selection := buildSelection(t)

	step := func(change func(st *ciStep)) func(j *ciJob) {
		return func(j *ciJob) { editRunSteps(j, "-tested", change) }
	}

	for name, tc := range map[string]struct {
		job    string
		mutate func(j *ciJob)
		want   string
	}{
		"push-skips-without-asking": {changesJobName, func(j *ciJob) {
			j.Outputs["root"] = "${{ github.event_name == 'push' && 'false' || steps.classify.outputs.contrib_npm }}"
			j.Outputs["realuser"] = "${{ steps.tested.outputs.same || steps.classify.outputs.root }}"
		}, "with a green full run: false, runs " + realUserLegName + ": false"},
		"answer-of-its-own": {changesJobName, step(func(st *ciStep) { st.Run = `echo "root=false" >> "$GITHUB_OUTPUT"  # -tested` }), "the step must run"},
		"in-the-queue-too":  {changesJobName, step(func(st *ciStep) { st.If = "github.event_name != 'pull_request'" }), "the step must run"},
		"failure-ignored":   {changesJobName, step(func(st *ciStep) { st.ContinueOnError = true }), "the step must run"},
		"other-commit":      {changesJobName, step(func(st *ciStep) { st.Env = map[string]string{"HEAD_SHA": "${{ github.event.before }}"} }), "the step must run"},
		"may-write":         {changesJobName, func(j *ciJob) { j.Permissions["actions"] = "write" }, "permissions"},
		"release-step-always": {changesJobName, func(j *ciJob) {
			editRunSteps(j, "this run tests exactly", func(st *ciStep) { st.If = "" })
		}, "only when the files are the same"},
		"release-without-race": {raceJobName, func(j *ciJob) { j.If = strings.Replace(j.If, "outputs.race", "outputs.root", 1) },
			"runs " + raceJobName + ": false, want true"},
		"lint-cache-left-out": {lintJobName, func(j *ciJob) { j.If = strings.Replace(j.If, "outputs.lint", "outputs.race", 1) },
			"runs " + lintJobName + ": false, want true"},
		"caches-each-time": {changesJobName, func(j *ciJob) { delete(j.Outputs, "caches") },
			"with a green full run: true, runs " + goCacheJobName + ": true, want false (new caches: true)"},
		"saves-a-cache": {testLegName, func(j *ciJob) { j.Steps = append(j.Steps, ciStep{Uses: "actions/cache/save@v4"}) }, "add it to cacheJobs"},
		"renamed-job":   {"Compat matrix", func(j *ciJob) { j.Name = "Compat" }, "with a green full run: true"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wf := readCI(t, path)
			editJob(&wf, tc.job, tc.mutate)

			if p := checkReuse(t, wf, selection); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
