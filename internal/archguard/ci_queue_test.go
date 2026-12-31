package archguard

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	lintJobName   = "Lint"
	missedJobName = "Missed by the selection"
	queueEvent    = "merge_group"

	// The two full runs of a day. They run what pull requests and the merge queue
	// left out, and the one at night also the slow parts.
	nightly   = "0 3 * * *"
	afternoon = "0 15 * * *"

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

// TestGuardMergeQueueRunsEverything keeps the merge queue a place that checks the
// commit that will land: the workflow runs on merge_group for every branch, the
// classifier says that everything runs, and only the selection leaves jobs out there.
// It keeps Build, Checks, Format and the guards, which read the whole tree and see
// what two changes break together. The tests of a change ran in its pull request, and
// everything runs twice a day on development. The five required checks report in the
// queue. Every step that compares with a base (new lint findings, ratchets) takes the
// commit the queue merges onto, and is red when the event does not name it.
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
	out = append(out, checkQueuePlans(t, wf, buildSelection(t))...)
	out = append(out, checkSchedule(wf)...)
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

// checkQueuePlans runs the selection as the queue does: each change runs the guards
// and Build, but for a change of only text, and none runs what the pull request did.
func checkQueuePlans(t *testing.T, wf ciWorkflow, selection string) []string {
	t.Helper()

	var out []string

	for name, c := range selectCases() {
		if c.want == selectFails {
			continue
		}

		text := c.want == runNoCode || name == "docker-command" || name == "engines-page" || name == "docker-lines-removed"
		c.event = queueEvent
		on, tests := jobsOf(t, wf, selection, c)

		if tests != "./internal/archguard" {
			out = append(out, fmt.Sprintf("the change %q tests %q in the merge queue, want the guards", name, tests))
		}

		for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
			job := wf.Jobs[id].Name
			if slices.Contains(notInTheQueue(), job) {
				continue
			}

			want := job == testLegName || slices.Contains(checksOfEveryRun(), job) || job == buildJobName && !text
			if on[job] != want {
				out = append(out, fmt.Sprintf("the change %q runs %q in the merge queue: %v, want %v", name, job, on[job], want))
			}
		}
	}

	return out
}

// checkSchedule wants exactly the night run and the run of the afternoon.
func checkSchedule(wf ciWorkflow) []string {
	var got []string

	entries, _ := wf.On["schedule"].([]any)
	for _, e := range entries {
		m, _ := e.(map[string]any)
		got = append(got, fmt.Sprint(m["cron"]))
	}

	if want := []string{nightly, afternoon}; !slices.Equal(got, want) {
		return []string{fmt.Sprintf("the workflow must run on the schedule %q, two full runs for what the merge queue left out, got %q", want, got)}
	}

	return nil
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

// checkMissingBase runs the step that compares without a base commit.
func checkMissingBase(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	var out []string

	dir, _ := gitRepo(t, map[string]string{"go.mod": "module example.com/m\n", "b/b.go": "package b"}, map[string]string{"b/b.go": "package b // new"})

	_, st := runStepOf(t, wf, lintJobName, "--new-from-rev")

	run := stepRun{script: st.Run, dir: dir, tools: map[string]string{"go": fakeGoList}, env: map[string]string{"BASE": noQueueBase}}
	if r := run.run(t); r.code == 0 {
		out = append(out, fmt.Sprintf("%q is green in the merge queue without a base commit", lintJobName))
	}

	if _, err := mergeBase(dir, noQueueBase); err == nil {
		out = append(out, "the ratchet guards accept a base that is no commit")
	}

	return out
}

// TestQueuePlansCatch proves checkQueuePlans on a selection that leaves out Build or
// the guards, or repeats what the pull request ran.
func TestQueuePlansCatch(t *testing.T) {
	t.Parallel()

	wf := readCI(t, filepath.Join(repo(t).root, ciFile))

	for answer, want := range map[string]string{
		"binary=false": `runs "Build" in the merge queue: false, want true`,
		"tests=":       `tests "" in the merge queue, want the guards`,
		"race=true":    `runs "` + raceJobName + `" in the merge queue: true, want false`,
	} {
		selection := filepath.Join(t.TempDir(), "ciselect")
		script := "#!/bin/sh\necho " + answer + ` >> "$GITHUB_OUTPUT"` + "\n"

		if err := os.WriteFile(selection, []byte(script), 0o700); err != nil { //nolint:gosec // a program the test runs
			t.Fatal(err)
		}

		if p := checkQueuePlans(t, wf, selection); !strings.Contains(strings.Join(p, "\n"), want) {
			t.Errorf("a selection that answers %q: problems = %v, want one with %q", answer, p, want)
		}
	}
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
		"selection-own-base": {base(changesJobName, "ciselect -base", "BASE_SHA", "${{ github.event.pull_request.base.sha }}"), "got BASE_SHA="},
		"no-full-run":        {func(wf *ciWorkflow) { wf.On["schedule"] = wf.On["schedule"].([]any)[:1] }, "what the merge queue left out"},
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
		"lint-unknown-base": {func(wf *ciWorkflow) {
			editJob(wf, lintJobName, func(j *ciJob) {
				editRunSteps(j, "--new-from-rev", func(st *ciStep) { st.Run = "true # --new-from-rev" })
			})
		}, `"Lint" is green in the merge queue without a base commit`},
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
