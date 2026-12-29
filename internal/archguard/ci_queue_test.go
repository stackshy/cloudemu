package archguard

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	lintJobName   = "Lint"
	missedJobName = "Missed by the selection"
	queueEvent    = "merge_group"

	// noQueueBase stands in for a missing base commit. It names no commit, so
	// what compares with it fails.
	noQueueBase = "merge_group-without-base_sha"

	// queueBase is the commit a run of the merge queue compares with: the one
	// the queue merges onto. The branch of the queue has a name of its own, and
	// github.base_ref is empty there.
	queueBase = "${{ github.event_name == 'merge_group' && (github.event.merge_group.base_sha || '" + noQueueBase + "') || "
)

// queueChecks are the checks the rules of development require, on a pull
// request and in the merge queue.
func queueChecks() []string {
	return []string{"Test", realUserGateName, terraformGateName, lintJobName, formatJobName}
}

// notInTheQueue are the jobs a run of the merge queue leaves out: they save
// caches, repeat rows at night or explain a red run of development.
func notInTheQueue() []string {
	return []string{goCacheJobName, missedJobName, nightlyJobName}
}

// TestGuardMergeQueueRunsEverything keeps the merge queue the place where
// nothing is left out: the workflow runs on merge_group for every branch, the
// classifier, run on a change of one page, says that everything runs, no step
// that selects or skips runs there, every job but notInTheQueue runs, and the
// five required checks are among them. Every step that compares with a base
// (new lint findings, ratchets, race on changed packages) takes the commit the
// queue merges onto, and is red when the event does not name it.
func TestGuardMergeQueueRunsEverything(t *testing.T) {
	t.Parallel()

	for _, p := range checkQueue(t, readCI(t, filepath.Join(repo(t).root, ciFile))) {
		t.Error(p)
	}
}

func checkQueue(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	var out []string

	if on, _ := wf.On[queueEvent].(map[string]any); len(on) != 1 || fmt.Sprint(on["types"]) != "[checks_requested]" {
		out = append(out, fmt.Sprintf("the workflow must run on merge_group with the type checks_requested and no filter, got %v", wf.On[queueEvent]))
	}

	out = append(out, checkQueueSelection(t, wf)...)
	out = append(out, checkQueueJobs(wf)...)
	out = append(out, checkQueueBases(wf)...)

	return append(out, checkMissingBase(t, wf)...)
}

// checkQueueSelection runs the classifier as the queue does, and wants no
// other step of the job to answer there.
func checkQueueSelection(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	var out []string

	j, st := runStepOf(t, wf, changesJobName, classifierStep)
	dir, ids := gitRepo(t, map[string]string{"base.txt": "base"}, map[string]string{"docs/guide.md": "x"})

	for name, v := range classify(t, st, dir, queueEvent, ids[0], ids[1]) {
		if name != "race_shards" && v != "true" {
			out = append(out, fmt.Sprintf("the classifier says %s=%s in the merge queue, want everything", name, v))
		}
	}

	for _, step := range j.Steps {
		if step.Run == "" || step.Run == st.Run {
			continue
		}

		// The last one runs on an answer of the second, which has none in the queue.
		if !slices.Contains([]string{selectIf, testedIf, "steps.tested.outputs.same == 'true'"}, step.If) {
			out = append(out, fmt.Sprintf("the step %q of %q selects jobs, so it may not run in the merge queue: if %q", step.Name, changesJobName, step.If))
		}
	}

	return out
}

// checkQueueJobs wants every job to run in the queue: one without a condition
// or with one that only names what the classifier said.
func checkQueueJobs(wf ciWorkflow) []string {
	var out, off []string

	for _, j := range wf.Jobs {
		if strings.Contains(j.If, "github.") {
			off = append(off, j.Name)
		}
	}

	slices.Sort(off)

	if want := slices.Sorted(slices.Values(notInTheQueue())); !slices.Equal(off, want) {
		out = append(out, fmt.Sprintf("the merge queue leaves out %q, it may leave out only %q", off, want))
	}

	for _, name := range queueChecks() {
		if jobByName(wf, name) == "" || slices.Contains(off, name) {
			out = append(out, fmt.Sprintf("the required check %q does not report in the merge queue", name))
		}
	}

	return out
}

// checkQueueBases wants every step that is given a base to compare with to take
// that of the queue there.
func checkQueueBases(wf ciWorkflow) []string {
	var out []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		for _, st := range wf.Jobs[id].Steps {
			for _, name := range slices.Sorted(maps.Keys(st.Env)) {
				v := st.Env[name]
				compares := strings.Contains(v, ".base.sha") || strings.Contains(v, "github.base_ref") && v != "${{ github.base_ref }}"

				if compares && !strings.HasPrefix(v, queueBase) && !strings.HasPrefix(st.If, "github.event_name == 'pull_request'") {
					out = append(out, fmt.Sprintf("%s: step %q must compare with the commit the merge queue merges onto, got %s=%s", id, st.Name, name, v))
				}
			}
		}
	}

	return out
}

// checkMissingBase runs the steps that compare without a base commit.
func checkMissingBase(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	var out []string

	dir, ids := gitRepo(t, map[string]string{"go.mod": "module example.com/m\n", "b/b.go": "package b"}, map[string]string{"b/b.go": "package b // new"})

	for job, marker := range map[string]string{lintJobName: "--new-from-rev", raceJobName: "go test -race"} {
		_, st := runStepOf(t, wf, job, marker)
		run := stepRun{script: st.Run, dir: dir, tools: map[string]string{"go": fakeGoList}, exprs: map[string]string{
			"github.event_name": queueEvent, "strategy.job-index": "0", "strategy.job-total": "1",
		}}

		run.env = map[string]string{"BASE": noQueueBase, "BASE_SHA": noQueueBase, "CLOUDEMU_SERVE": serveGuards}
		if r := run.run(t); r.code == 0 {
			out = append(out, fmt.Sprintf("%q is green in the merge queue without a base commit", job))
		}

		run.env["BASE_SHA"] = ids[0]
		if r := run.run(t); job == raceJobName && !slices.Contains(racedPackages(r.calls), "example.com/m/b") {
			out = append(out, fmt.Sprintf("%q does not race-test the changed package in the merge queue: %v", job, r.calls))
		}
	}

	if _, err := mergeBase(dir, noQueueBase); err == nil {
		out = append(out, "the ratchet guards accept a base that is no commit")
	}

	return out
}

// TestMergeQueueCatches proves the guard on what would let a change land
// without a check.
func TestMergeQueueCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	base := func(job, marker, name, value string) func(wf *ciWorkflow) {
		return func(wf *ciWorkflow) {
			editJob(wf, job, func(j *ciJob) {
				editRunSteps(j, marker, func(st *ciStep) {
					st.Env = maps.Clone(st.Env)
					st.Env[name] = value
				})
			})
		}
	}

	for name, tc := range map[string]struct {
		mutate func(wf *ciWorkflow)
		want   string
	}{
		"no-queue-run":   {func(wf *ciWorkflow) { delete(wf.On, queueEvent) }, "must run on merge_group"},
		"other-branches": {func(wf *ciWorkflow) { wf.On[queueEvent] = map[string]any{"branches": []any{"main"}} }, "no filter"},
		"selection": {func(wf *ciWorkflow) {
			editJob(wf, changesJobName, func(j *ciJob) {
				editRunSteps(j, "ciselect -base", func(st *ciStep) { st.If = "github.event_name != 'push'" })
			})
		}, "selects jobs, so it may not run in the merge queue"},
		"classified-by-files": {func(wf *ciWorkflow) {
			editJob(wf, changesJobName, func(j *ciJob) {
				editRunSteps(j, classifierStep, func(st *ciStep) {
					st.Run = strings.Replace(st.Run, "emit true true $mods; exit 0", "emit false false; exit 0", 1)
				})
			})
		}, "says root=false in the merge queue"},
		"job-left-out": {func(wf *ciWorkflow) {
			editJob(wf, releaseJobName, func(j *ciJob) { j.If = "${{ !cancelled() && github.event_name != 'merge_group' }}" })
		}, "the merge queue leaves out"},
		"required-check-left-out": {func(wf *ciWorkflow) {
			editJob(wf, formatJobName, func(j *ciJob) { j.If = "${{ github.event_name == 'pull_request' }}" })
		}, `the required check "Format" does not report`},
		"required-check-renamed": {func(wf *ciWorkflow) {
			editJob(wf, formatJobName, func(j *ciJob) { j.Name = "Format code" })
		}, `the required check "Format" does not report`},
		"ratchets-own-branch": {base(ratchetJobName, "TestGuardRatchetsOnlyShrink", envRatchetBase,
			"origin/${{ github.base_ref || github.ref_name }}"), "got " + envRatchetBase},
		"lint-own-branch": {base(lintJobName, "--new-from-rev", "BASE", "origin/${{ github.base_ref || 'development' }}"), "got BASE="},
		"race-no-base":    {base(raceJobName, "go test -race", "BASE_SHA", "${{ github.event.pull_request.base.sha }}"), "got BASE_SHA="},
		"lint-unknown-base": {func(wf *ciWorkflow) {
			editJob(wf, lintJobName, func(j *ciJob) {
				editRunSteps(j, "--new-from-rev", func(st *ciStep) { st.Run = "true # --new-from-rev" })
			})
		}, `"Lint" is green in the merge queue without a base commit`},
		"race-unknown-base": {func(wf *ciWorkflow) {
			editJob(wf, raceJobName, func(j *ciJob) {
				editRunSteps(j, "go test -race", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, `if [ -n "${BASE_SHA:-}" ]`, `if git rev-parse --verify "$BASE_SHA"`, 1)
				})
			})
		}, "is green in the merge queue without a base commit"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wf := readCI(t, path)
			tc.mutate(&wf)

			if p := checkQueue(t, wf); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
