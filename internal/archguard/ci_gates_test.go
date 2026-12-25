package archguard

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const testLegName = "Test (${{ matrix.shard }}/${{ strategy.job-total }})"

// ciGates maps each aggregating gate, the check a branch rule requires, to
// the matrix job it reports on.
func ciGates() map[string]string {
	return map[string]string{"Test": testLegName, realUserGateName: realUserLegName, terraformGateName: terraformLegName}
}

// gateIf is the only condition a gate job may have: it runs whatever its
// legs did, and only a superseded (cancelled) run skips it. With the
// default condition a failed leg would skip the gate, and a skipped
// required check counts as passed.
const gateIf = "${{ !cancelled() }}"

var classifierOutput = regexp.MustCompile(`needs\.changes\.outputs\.([a-z_]+)`)

// TestGuardGatesFailClosed keeps every aggregating gate fail-closed: it runs
// each gate's scripts (bash -e, as GitHub does) for every combination of its
// legs' result, the classifier's result and the classifier output the legs
// skip on, and wants the gate to pass only when the legs succeeded, or when
// they were skipped on a successful classifier run that said false. The gate
// job runs on ${{ !cancelled() }}, needs the classifier and its legs, reads
// the same classifier output as the legs' condition, and no step of it has a
// condition or continue-on-error.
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
		out = append(out, checkGate(t, wf, gate, ciGates()[gate])...)
	}

	return out
}

func checkGate(t *testing.T, wf ciWorkflow, gateName, legsName string) []string {
	t.Helper()

	gateID, legsID := jobByName(wf, gateName), jobByName(wf, legsName)
	if gateID == "" || legsID == "" {
		return []string{fmt.Sprintf("no gate job %q or legs job %q", gateName, legsName)}
	}

	gate, legs := wf.Jobs[gateID], wf.Jobs[legsID]

	var out []string

	if gate.If != gateIf {
		out = append(out, fmt.Sprintf("gate %q must run on %s, got if: %q", gateName, gateIf, gate.If))
	}

	if !slices.Contains(gate.Needs, "changes") || !slices.Contains(gate.Needs, legsID) {
		out = append(out, fmt.Sprintf("gate %q must need changes and %s, got %v", gateName, legsID, gate.Needs))
	}

	if truthy(gate.ContinueOnError) || len(gate.Steps) == 0 {
		out = append(out, fmt.Sprintf("gate %q has continue-on-error or no step", gateName))
	}

	output := classifierOutput.FindStringSubmatch(legs.If)
	gateOutputs := classifierOutput.FindAllStringSubmatch(runs(gate), -1)

	if output == nil || len(gateOutputs) == 0 {
		return append(out, fmt.Sprintf("gate %q and its legs must both read a needs.changes.outputs value", gateName))
	}

	for _, m := range gateOutputs {
		if m[1] != output[1] {
			out = append(out, fmt.Sprintf("gate %q reads needs.changes.outputs.%s, its legs skip on %s", gateName, m[1], output[1]))
		}
	}

	for _, st := range gate.Steps {
		if st.If != "" || truthy(st.ContinueOnError) || st.Shell != "" || st.Uses != "" {
			out = append(out, fmt.Sprintf("gate %q step %q must be a plain run step: no if, continue-on-error, shell or uses", gateName, st.Name))
		}
	}

	if len(out) > 0 {
		return out
	}

	return gateBehaviour(t, gate, gateName, legsID, output[1])
}

// gateBehaviour runs the gate for every combination of results.
func gateBehaviour(t *testing.T, gate ciJob, gateName, legsID, output string) []string {
	t.Helper()

	results := []string{"success", "failure", "cancelled", "skipped"}

	var out []string

	for _, legs := range results {
		for _, changes := range results {
			for _, value := range []string{"true", "false", ""} {
				exprs := map[string]string{
					"needs." + legsID + ".result":     legs,
					"needs.changes.result":            changes,
					"needs.changes.outputs." + output: value,
				}

				passed := true

				for _, st := range gate.Steps {
					if r := (stepRun{script: st.Run, exprs: exprs, dir: t.TempDir()}).run(t); r.code != 0 {
						passed = false
					}
				}

				want := legs == "success" || (legs == "skipped" && changes == "success" && value == "false")
				if passed != want {
					out = append(out, fmt.Sprintf("gate %q with legs %s, classifier %s and %s=%q: passed=%v, want %v",
						gateName, legs, changes, output, value, passed, want))
				}
			}
		}
	}

	return out
}

// TestGatesFailClosedCatches proves the gate guard: the real gates pass, and
// each weakened gate is reported.
func TestGatesFailClosedCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	if p := checkGates(t, readCI(t, path)); len(p) > 0 {
		t.Fatalf("the real workflow fails: %v", p)
	}

	for name, tc := range map[string]struct {
		mutate func(wf *ciWorkflow)
		want   string
	}{
		"realuser-exit-0": {func(wf *ciWorkflow) {
			editJob(wf, realUserGateName, func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) { st.Run = strings.Replace(st.Run, "exit 1", "exit 0", 1) })
			})
		}, "legs failure"},
		"test-ends-true": {func(wf *ciWorkflow) {
			editJob(wf, "Test", func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) { st.Run = strings.Replace(st.Run, "exit 1", "true", 1) })
			})
		}, "\"Test\" with legs"},
		"terraform-accepts-any-skip": {func(wf *ciWorkflow) {
			editJob(wf, terraformGateName, func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, `[ "${{ needs.changes.result }}" = success ] && `, "", 1)
				})
			})
		}, "classifier failure"},
		"default-if": {func(wf *ciWorkflow) { editJob(wf, realUserGateName, func(j *ciJob) { j.If = "" }) }, "must run on"},
		"needs-legs": {func(wf *ciWorkflow) { editJob(wf, terraformGateName, func(j *ciJob) { j.Needs = ciList{"changes"} }) }, "must need"},
		"other-output": {func(wf *ciWorkflow) {
			editJob(wf, "Test", func(j *ciJob) {
				editRunSteps(j, "exit 1", func(st *ciStep) {
					st.Run = strings.ReplaceAll(st.Run, "needs.changes.outputs.root", "needs.changes.outputs.code")
				})
			})
		}, "reads needs.changes.outputs.code"},
		"step-if": {func(wf *ciWorkflow) {
			editJob(wf, realUserGateName, func(j *ciJob) { editRunSteps(j, "exit 1", func(st *ciStep) { st.If = "failure()" }) })
		}, "plain run step"},
	} {
		t.Run(name, func(t *testing.T) {
			wf := readCI(t, path)
			tc.mutate(&wf)

			if p := checkGates(t, wf); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
