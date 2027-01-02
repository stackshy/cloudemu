package archguard

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const testLegName = "Test (${{ matrix.shard }}/${{ strategy.job-total }})"

// testGateJobs are the jobs the "Test" gate reports on besides its shards.
// The ruleset requires only Test, Real-user (Docker), Contrib (terraform),
// Lint and Format, so these fail the PR only through
// the Test gate.
func testGateJobs() []string {
	return append([]string{buildJobName, releaseJobName, raceJobName, checksJobName, compatJobName, compileJobName},
		slices.Sorted(maps.Keys(contribGateJobs()))...)
}

// contribGateJobs are the contrib module jobs of the "Test" gate, each with
// the classifier output it skips on. The other jobs of a gate skip on the
// output of its legs.
func contribGateJobs() map[string]string {
	return map[string]string{
		"Contrib (dockerengine)":   "contrib_dockerengine",
		"Contrib (realengine)":     "contrib_realengine",
		"Contrib (server)":         "contrib_server",
		"Contrib (testcontainers)": "contrib_testcontainers",
	}
}

// codeGateJobs are the jobs of a gate that a change of only text or of single
// services skips, each with the classifier output it skips on.
func codeGateJobs() map[string]string {
	return map[string]string{
		buildJobName: "binary", releaseJobName: "release", raceJobName: "race", compatJobName: "compat",
		compileJobName:    "contrib_compile",
		realUserImageName: "image",
	}
}

// ciGates maps each aggregating gate, the check a branch rule requires, to
// the jobs it reports on. The first is its matrix job, whose condition names
// the classifier output the gate's skip rule reads.
func ciGates() map[string][]string {
	return map[string][]string{
		"Test":            append([]string{testLegName}, testGateJobs()...),
		realUserGateName:  {realUserLegName, realUserImageName},
		terraformGateName: {terraformLegName},
	}
}

// gateIf is the only condition a gate job may have: it runs whatever its
// legs did, and only a superseded (cancelled) run skips it. With the
// default condition a failed leg would skip the gate, and a skipped
// required check counts as passed.
const gateIf = "${{ !cancelled() }}"

var classifierOutput = regexp.MustCompile(`needs\.changes\.outputs\.([a-z_]+)`)

// TestGuardGatesFailClosed keeps every aggregating gate fail-closed: it runs
// each gate's scripts (bash -e, as GitHub does) for every result of each job
// it reports on, the classifier's result and the classifier output each job
// skips on, and wants the gate to pass only when each job succeeded, or was
// skipped on a successful classifier run that said false for that job's
// output. The gate job runs on ${{ !cancelled() }}, needs the classifier and
// every job of ciGates, reads only the classifier outputs its jobs skip on,
// each other job runs always or skips only on its output (the legs' output,
// or its contribGateJobs or codeGateJobs output), and no step of the gate has a condition or
// continue-on-error.
func TestGuardGatesFailClosed(t *testing.T) {
	t.Parallel()

	wf := readCI(t, filepath.Join(repo(t).root, ciFile))

	for _, p := range checkGates(t, wf) {
		t.Error(p)
	}
}

func checkGates(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	var out []string

	for _, gate := range slices.Sorted(maps.Keys(ciGates())) {
		out = append(out, checkGate(t, wf, gate)...)
	}

	return out
}

func checkGate(t *testing.T, wf ciWorkflow, gateName string) []string {
	t.Helper()

	gateID := jobByName(wf, gateName)
	if gateID == "" {
		return []string{fmt.Sprintf("no gate job %q", gateName)}
	}

	var ids, out []string

	for _, name := range ciGates()[gateName] {
		id := jobByName(wf, name)
		if id == "" {
			out = append(out, fmt.Sprintf("gate %q reports on job %q, which is missing", gateName, name))

			continue
		}

		ids = append(ids, id)
	}

	if len(out) > 0 {
		return out
	}

	gate := wf.Jobs[gateID]

	if gate.If != gateIf {
		out = append(out, fmt.Sprintf("gate %q must run on %s, got if: %q", gateName, gateIf, gate.If))
	}

	for _, id := range append([]string{"changes"}, ids...) {
		if !slices.Contains(gate.Needs, id) {
			out = append(out, fmt.Sprintf("gate %q must need %s, got %v", gateName, id, gate.Needs))
		}
	}

	if truthy(gate.ContinueOnError) || len(gate.Steps) == 0 {
		out = append(out, fmt.Sprintf("gate %q has continue-on-error or no step", gateName))
	}

	output := classifierOutput.FindStringSubmatch(wf.Jobs[ids[0]].If)
	gateOutputs := classifierOutput.FindAllStringSubmatch(runs(gate), -1)

	if output == nil || len(gateOutputs) == 0 {
		return append(out, fmt.Sprintf("gate %q and its legs must both read a needs.changes.outputs value", gateName))
	}

	outputs := jobOutputs(gateName, ids, output[1])
	known := slices.Sorted(maps.Values(outputs))

	for _, m := range gateOutputs {
		if !slices.Contains(known, m[1]) {
			out = append(out, fmt.Sprintf("gate %q reads needs.changes.outputs.%s, which none of its jobs skips on %v",
				gateName, m[1], slices.Compact(known)))
		}
	}

	out = append(out, checkGateJobConditions(wf, gateName, ids[1:], outputs)...)

	for _, st := range gate.Steps {
		if st.If != "" || truthy(st.ContinueOnError) || st.Shell != "" || st.Uses != "" {
			out = append(out, fmt.Sprintf("gate %q step %q must be a plain run step: no if, continue-on-error, shell or uses", gateName, st.Name))
		}
	}

	if len(out) > 0 {
		return out
	}

	return gateBehaviour(t, gate, gateName, ids, outputs)
}

// jobOutputs maps each job id of a gate (ids, in ciGates order) to the
// classifier output it skips on: its contribGateJobs or codeGateJobs output, or
// legsOutput.
func jobOutputs(gateName string, ids []string, legsOutput string) map[string]string {
	out := make(map[string]string, len(ids))

	for i, name := range ciGates()[gateName] {
		out[ids[i]] = cmp.Or(contribGateJobs()[name], codeGateJobs()[name], legsOutput)
	}

	return out
}

// checkGateJobConditions wants every other job of a gate to run always, or
// to skip only on its classifier output: the gate passes a skip only when
// the classifier says the job does not apply.
func checkGateJobConditions(wf ciWorkflow, gateName string, ids []string, outputs map[string]string) []string {
	var out []string

	for _, id := range ids {
		cond := wf.Jobs[id].If
		if cond == "" {
			continue
		}

		if m := classifierOutput.FindAllStringSubmatch(cond, -1); len(m) != 1 || m[0][1] != outputs[id] {
			out = append(out, fmt.Sprintf("gate %q needs %s, which may skip only on needs.changes.outputs.%s, got if: %q",
				gateName, id, outputs[id], cond))
		}
	}

	return out
}

// gateBehaviour runs the gate for every result of each job, the other jobs
// passing, and for every result of all jobs at once, against every
// classifier result and value of their outputs. Every other output gets the
// opposite value, so a gate that reads the wrong output for a job fails.
func gateBehaviour(t *testing.T, gate ciJob, gateName string, ids []string, outputs map[string]string) []string {
	t.Helper()

	results := []string{"success", "failure", "cancelled", "skipped"}
	opposite := map[string]string{"true": "false", "false": "true", "": "false"}
	dir := t.TempDir()

	var out []string

	for _, changes := range results {
		for _, value := range []string{"true", "false", ""} {
			for _, r := range results {
				for _, set := range gateJobSets(ids) {
					exprs := map[string]string{"needs.changes.result": changes}

					for _, id := range ids {
						exprs["needs."+id+".result"] = "success"
						exprs["needs.changes.outputs."+outputs[id]] = opposite[value]
					}

					for _, id := range set {
						exprs["needs."+id+".result"] = r
						exprs["needs.changes.outputs."+outputs[id]] = value
					}

					passed := true

					for _, st := range gate.Steps {
						if res := (stepRun{script: st.Run, exprs: exprs, dir: dir}).run(t); res.code != 0 {
							passed = false
						}
					}

					want := r == "success" || (r == "skipped" && changes == "success" && value == "false")
					if passed != want {
						out = append(out, fmt.Sprintf("gate %q with %s %s, classifier %s and its output %q, the others %q: passed=%v, want %v",
							gateName, strings.Join(set, "+"), r, changes, value, opposite[value], passed, want))
					}
				}
			}
		}
	}

	return out
}

// gateJobSets are the sets of jobs gateBehaviour gives one result: each job
// alone, then all of them.
func gateJobSets(ids []string) [][]string {
	sets := make([][]string, 0, len(ids)+1)

	for _, id := range ids {
		sets = append(sets, []string{id})
	}

	if len(ids) > 1 {
		sets = append(sets, ids)
	}

	return sets
}

// TestGatesFailClosedCatches proves the gate guard: the real gates pass, and
// each weakened gate is reported.
func TestGatesFailClosedCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	if p := checkGates(t, readCI(t, path)); len(p) > 0 {
		t.Fatalf("the real workflow fails: %v", p)
	}

	type mutation struct {
		gate   string
		mutate func(wf *ciWorkflow)
		want   string
	}

	cases := map[string]mutation{
		"realuser-exit-0": {realUserGateName, func(wf *ciWorkflow) {
			editJob(wf, realUserGateName, func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) { st.Run = strings.Replace(st.Run, "exit 1", "exit 0", 1) })
			})
		}, "with realuser failure"},
		"realuser-ignores-image": {realUserGateName, func(wf *ciWorkflow) {
			editJob(wf, realUserGateName, func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) {
					st.Run = dropLines(st.Run, "passed image")
				})
			})
		}, "with realuser-image failure"},
		"image-skip-read-from-the-binary-legs": {realUserGateName, func(wf *ciWorkflow) {
			editJob(wf, realUserGateName, func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, `"${{ needs.realuser-image.result }}" "${{ needs.changes.outputs.image }}"`,
						`"${{ needs.realuser-image.result }}" "${{ needs.changes.outputs.realuser }}"`, 1)
				})
			})
		}, "with realuser-image skipped"},
		"compat-skip-read-from-program": {"Test", func(wf *ciWorkflow) {
			editJob(wf, "Test", func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, `"${{ needs.changes.outputs.compat }}"`, `"$changes_race"`, 1)
				})
			})
		}, "with compat skipped"},
		"test-ends-true": {"Test", func(wf *ciWorkflow) {
			editJob(wf, "Test", func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) { st.Run = strings.Replace(st.Run, "exit 1", "true", 1) })
			})
		}, "\"Test\" with test failure"},
		"terraform-accepts-any-skip": {terraformGateName, func(wf *ciWorkflow) {
			editJob(wf, terraformGateName, func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, `[ "${{ needs.changes.result }}" = success ] && `, "", 1)
				})
			})
		}, "classifier failure"},
		"default-if": {realUserGateName, func(wf *ciWorkflow) { editJob(wf, realUserGateName, func(j *ciJob) { j.If = "" }) }, "must run on"},
		"needs-legs": {terraformGateName, func(wf *ciWorkflow) {
			editJob(wf, terraformGateName, func(j *ciJob) { j.Needs = ciList{"changes"} })
		}, "must need"},
		"other-output": {"Test", func(wf *ciWorkflow) {
			editJob(wf, "Test", func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) {
					st.Run = strings.ReplaceAll(st.Run, "needs.changes.outputs.root", "needs.changes.outputs.code")
				})
			})
		}, "reads needs.changes.outputs.code"},
		"step-if": {realUserGateName, func(wf *ciWorkflow) {
			editJob(wf, realUserGateName, func(j *ciJob) { editRunSteps(j, "exit 1", func(st *ciStep) { st.If = "failure()" }) })
		}, "plain run step"},
		"test-ignores-race": {"Test", func(wf *ciWorkflow) {
			editJob(wf, "Test", func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) { st.Run = dropLines(st.Run, "needs.race.result") })
			})
		}, "with race failure"},
		"race-skips-on-push": {"Test", func(wf *ciWorkflow) {
			editJob(wf, raceJobName, func(j *ciJob) { j.If = "${{ github.event_name == 'push' }}" })
		}, "may skip only on needs.changes.outputs.race"},
		"race-skip-read-from-root": {"Test", func(wf *ciWorkflow) {
			editJob(wf, "Test", func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, `"${{ needs.race.result }}" "$changes_race"`, `"${{ needs.race.result }}" "$changes_root"`, 1)
				})
			})
		}, "with race skipped"},
		"build-skips-when-a-leg-needs-it": {"Test", func(wf *ciWorkflow) {
			editJob(wf, buildJobName, func(j *ciJob) { j.If = "${{ !cancelled() && needs.changes.outputs.program != 'false' }}" })
		}, "may skip only on needs.changes.outputs.binary"},
		"tests-skip-on-text": {"Test", func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) { j.If = "${{ !cancelled() && needs.changes.outputs.program != 'false' }}" })
		}, "reads needs.changes.outputs.root, which none of its jobs skips on"},
		"test-ignores-contrib": {"Test", func(wf *ciWorkflow) {
			editJob(wf, "Test", func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) { st.Run = dropLines(st.Run, "needs.contrib-realengine.result") })
			})
		}, "with contrib-realengine failure"},
		"contrib-skip-read-from-root": {"Test", func(wf *ciWorkflow) {
			editJob(wf, "Test", func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, `"${{ needs.changes.outputs.contrib_server }}"`, `"$changes_root"`, 1)
				})
			})
		}, "with contrib-server skipped"},
		"contrib-skips-on-root": {"Test", func(wf *ciWorkflow) {
			editJob(wf, "Contrib (dockerengine)", func(j *ciJob) {
				j.If = "${{ !cancelled() && needs.changes.outputs.root != 'false' }}"
			})
		}, "may skip only on needs.changes.outputs.contrib_dockerengine"},
	}

	// Dropping any job from the Test gate's needs is reported.
	for _, name := range testGateJobs() {
		cases["test-drops-"+name] = mutation{"Test", func(wf *ciWorkflow) {
			id := jobByName(*wf, name)
			editJob(wf, "Test", func(j *ciJob) {
				j.Needs = slices.DeleteFunc(slices.Clone(j.Needs), func(n string) bool { return n == id })
			})
		}, "must need " + jobByName(readCI(t, path), name) + ","}
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wf := readCI(t, path)
			tc.mutate(&wf)

			if p := checkGate(t, wf, tc.gate); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}

// dropLines returns s without the lines that contain sub.
func dropLines(s, sub string) string {
	lines := strings.Split(s, "\n")

	return strings.Join(slices.DeleteFunc(lines, func(l string) bool { return strings.Contains(l, sub) }), "\n")
}
