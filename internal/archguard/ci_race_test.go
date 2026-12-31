package archguard

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fakeGoList prints twelve packages for go list ./..., more than there are shards,
// and logs nothing else. For the load rows it also prints the variables that decide
// whether they start a serve and build it with -race.
const fakeGoList = `case "$*" in *TestServeLoad*) echo "load rows: CLOUDEMU_SERVE=$CLOUDEMU_SERVE CLOUDEMU_SERVE_RACE=$CLOUDEMU_SERVE_RACE." ;; esac
if [ "$*" = "list ./..." ]; then for i in 1 2 3 4 5 6 7 8 9 10 11 12; do echo "example.com/m/p$i"; done; fi`

// contribRaceSkip is how the Race step leaves the tofu lifecycle rows out of
// a contrib module's race run: Contrib (terraform) runs them.
const contribRaceSkip = "-skip ^TestTerraformLifecycle$"

// raceShardMatrix is the shard list of the Race matrix: the classifier's
// answer, and every shard when it gave none.
const raceShardMatrix = "${{ fromJSON(needs.changes.outputs.race_shards || '[1, 2, 3, 4, 5, 6, 7, 8, 9, 10]') }}"

// TestGuardRaceOnChangedPackages keeps the race detector on everything a pull request
// can change. No pull request runs it: at night, on manual dispatch, on a push that no
// run tested and on a pull request to master the Race step must race-test the whole
// tree and every contrib module, with -race and -count=1, the modules without the tofu
// lifecycle rows. A pull request to master also runs the load rows on a race-built
// serve. The run of the afternoon races a fixed subset with the load rows. The step
// runs once per shard, 4 in the afternoon and else 10, and no package or command may
// be in no shard or in two.
func TestGuardRaceOnChangedPackages(t *testing.T) {
	t.Parallel()

	wf := readCI(t, filepath.Join(repo(t).root, ciFile))

	for _, p := range checkRace(t, wf) {
		t.Error(p)
	}
}

func checkRace(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	j, st := runStepOf(t, wf, raceJobName, "go test -race")
	few, many, out := raceShardLists(t, wf, j)

	if len(few) == 0 || len(many) == 0 {
		return out
	}

	if st.Env["BASE_REF"] != "${{ github.base_ref }}" {
		out = append(out, fmt.Sprintf("the Race step must know the branch it merges into, got BASE_REF=%q", st.Env["BASE_REF"]))
	}

	if want := "${{ github.event.schedule == '" + afternoon + "' }}"; st.Env["AFTERNOON"] != want {
		out = append(out, fmt.Sprintf("the Race step must know the run of the afternoon: AFTERNOON must be %s, got %q", want, st.Env["AFTERNOON"]))
	}

	dir, _ := gitRepo(t, map[string]string{"contrib/x/go.mod": "module x\n", "contrib/y/y.go": "package y", "contrib/z/go.mod": "module z\n"},
		map[string]string{"new.go": "package m"})
	run := func(shards []string, base, afternoon string) result {
		return runRaceShards(t, shards, stepRun{script: st.Run, dir: dir, exprs: map[string]string{}, tools: map[string]string{"go": fakeGoList},
			env: map[string]string{"CLOUDEMU_SERVE": "guards", "BASE_REF": base, "AFTERNOON": afternoon}})
	}

	r := run(few, "", "true")
	if len(checkLoadRace(r)) > 0 || r.code != 0 || len(loadRuns(r.calls)) != 1 || len(racedPackages(r.calls)) > 0 || len(contribRaces(r.calls)) > 0 {
		out = append(out, fmt.Sprintf("in the afternoon the Race step must run its fixed subset with the load rows, ran %v", r.calls))
	}

	out = append(out, checkRaceCalls(r)...)

	for _, base := range []string{"", "master"} {
		r := run(many, base, "false")

		if loads := loadRuns(r.calls); base == "master" && (len(checkLoadRace(r)) > 0 || len(loads) != 1) {
			out = append(out, "a pull request to master must run the load rows on a race-built serve once")
		} else if base == "" && len(loads) > 0 {
			out = append(out, "the night run has the load rows in Real-user nightly, not in Race")
		}

		raced := racedPackages(r.calls)
		slices.Sort(raced)

		tree := slices.DeleteFunc(slices.Clone(r.calls), func(c string) bool { return strings.Contains(c, "TestServeLoad") })

		if want := treePackages(); r.code != 0 || !slices.Equal(raced, want) || !allNightlyRuns(tree) {
			out = append(out, fmt.Sprintf("with the base %q the Race step must run %q with every package in exactly one shard, ran %v", base, nightlyRaceRun, r.calls))
		}

		want := []string{"go -C contrib/x test -race -count=1 -timeout 40m " + contribRaceSkip + " ./...", "go -C contrib/z test -race -count=1 -timeout 40m " + contribRaceSkip + " ./..."}
		if got := slices.Sorted(slices.Values(contribRaces(r.calls))); !slices.Equal(got, want) {
			out = append(out, fmt.Sprintf("the Race step must race each contrib module once, want %v, ran %v", want, got))
		}

		out = append(out, checkRaceCalls(r)...)
	}

	return out
}

// checkRaceCalls wants -race and -count=1 on every test command, and each of them in
// one shard.
func checkRaceCalls(r result) []string {
	var out []string

	for _, c := range r.calls {
		if (strings.HasPrefix(c, "go test") || strings.HasPrefix(c, "go -C ")) && (!strings.Contains(c, " -race") || !strings.Contains(c, " -count=1")) {
			out = append(out, fmt.Sprintf("the Race step runs %q without -race or -count=1", c))
		}

		// The fake go list names the packages of the whole tree.
		if strings.Contains(c, "example.com/m/") && (strings.Contains(c, " -run") || strings.Contains(c, " -skip") || strings.Contains(c, " -short")) {
			out = append(out, fmt.Sprintf("the Race step filters the tests of the whole tree: %q", c))
		}
	}

	for _, c := range repeated(r.calls) {
		if strings.Contains(c, " test ") {
			out = append(out, fmt.Sprintf("the Race step runs %q in more than one shard", c))
		}
	}

	return out
}

// contribRaces are the calls that test a contrib module.
func contribRaces(calls []string) []string {
	return slices.DeleteFunc(slices.Clone(calls), func(c string) bool { return !strings.HasPrefix(c, "go -C ") })
}

// loadRuns are the calls that run the load rows.
func loadRuns(calls []string) []string {
	return slices.DeleteFunc(slices.Clone(calls), func(c string) bool { return !strings.Contains(c, "TestServeLoad") })
}

// raceShardLists wants the Race matrix to take its shards from the classifier, and
// returns those of the run of the afternoon, few, and of any other run, many.
func raceShardLists(t *testing.T, wf ciWorkflow, j ciJob) (few, many []string, out []string) {
	t.Helper()

	if got := fmt.Sprint(j.Strategy.Matrix["shard"]); got != raceShardMatrix {
		return nil, nil, []string{fmt.Sprintf("the Race matrix must take its shards from the classifier, %s, got %s", raceShardMatrix, got)}
	}

	_, st := runStepOf(t, wf, changesJobName, classifierStep)
	dir, ids := gitRepo(t, map[string]string{"base.txt": "base"}, map[string]string{"a/a.go": "package a"})

	for _, event := range []string{"push", "schedule", "workflow_dispatch", "pull_request"} {
		many = shardList(classify(t, st, dir, event, ids[0], ids[1])["race_shards"])
		if len(many) != treeRaceShards {
			out = append(out, fmt.Sprintf("the classifier gives the Race shards %v on %s, want %d", many, event, treeRaceShards))
		}
	}

	st.Env = map[string]string{"AFTERNOON": "true"}
	if few = shardList(classify(t, st, dir, "schedule", ids[0], ids[1])["race_shards"]); len(few) != 4 {
		out = append(out, fmt.Sprintf("the classifier gives the Race shards %v in the afternoon, want 4", few))
	}

	return few, many, out
}

// shardList parses a race_shards output, nil when it is no list of numbers.
func shardList(s string) []string {
	var ids []int
	if json.Unmarshal([]byte(s), &ids) != nil {
		return nil
	}

	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strconv.Itoa(id))
	}

	return out
}

// runRaceShards runs the step for every shard with the strategy values
// GitHub gives it, and joins the calls and the output.
func runRaceShards(t *testing.T, shards []string, st stepRun) result {
	t.Helper()

	var all result

	for i := range shards {
		st.exprs = maps.Clone(st.exprs)
		st.exprs["strategy.job-index"] = strconv.Itoa(i)
		st.exprs["strategy.job-total"] = strconv.Itoa(len(shards))

		r := st.run(t)
		all.code = max(all.code, r.code)
		all.output += r.output
		all.calls = append(all.calls, r.calls...)
	}

	return all
}

// treePackages are the packages fakeGoList prints for ./...
func treePackages() []string {
	var out []string

	for i := range 12 {
		out = append(out, "example.com/m/p"+strconv.Itoa(i+1))
	}

	slices.Sort(out)

	return out
}

// allNightlyRuns reports whether every go test call is the nightly run.
func allNightlyRuns(calls []string) bool {
	return !slices.ContainsFunc(calls, func(c string) bool {
		return strings.HasPrefix(c, "go test") && !strings.HasPrefix(c, strings.TrimSuffix(nightlyRaceRun, "$tree"))
	})
}

// repeated returns the calls that occur more than once, sorted.
func repeated(calls []string) []string {
	sorted := slices.Sorted(slices.Values(calls))

	var out []string

	for i := 1; i < len(sorted); i++ {
		if sorted[i] == sorted[i-1] {
			out = append(out, sorted[i])
		}
	}

	return slices.Compact(out)
}

// checkLoadRace wants the load rows run on a serve the harness builds with
// -race: CLOUDEMU_SERVE_RACE=1, and not CLOUDEMU_SERVE=guards, which skips
// every row.
func checkLoadRace(r result) []string {
	ran := slices.ContainsFunc(r.calls, func(c string) bool {
		return strings.Contains(c, "-run ^TestServeLoad$ ") && strings.HasSuffix(c, " ./cmd/cloudemu")
	})

	if !ran || !strings.Contains(r.output, "load rows: CLOUDEMU_SERVE= CLOUDEMU_SERVE_RACE=1.") {
		return []string{"the Race step does not run TestServeLoad of ./cmd/cloudemu on a race-built serve " +
			"(CLOUDEMU_SERVE_RACE=1 without CLOUDEMU_SERVE=guards)"}
	}

	return nil
}

// racedPackages returns the package arguments of every go test -race call.
func racedPackages(calls []string) []string {
	var out []string

	for _, c := range calls {
		if !strings.HasPrefix(c, "go test ") || !strings.Contains(c, " -race") {
			continue
		}

		for _, a := range strings.Fields(c)[2:] {
			if strings.HasPrefix(a, "example.com/") {
				out = append(out, a)
			}
		}
	}

	return out
}

// TestRaceOnChangedPackagesCatches proves the Race guard on breaks of the
// step.
func TestRaceOnChangedPackagesCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	if p := checkRace(t, readCI(t, path)); len(p) > 0 {
		t.Fatalf("the real workflow fails: %v", p)
	}

	for name, tc := range map[string]struct {
		from, to, want string
	}{
		"no-race":                 {nightlyRaceRun, "go test -count=1 -timeout 40m $tree", "without -race or -count=1"},
		"tree-filtered":           {nightlyRaceRun, nightlyRaceRun + " -run TestConcurrent", "filters the tests of the whole tree"},
		"cached":                  {nightlyRaceRun, "go test -race -timeout 40m $tree", "without -race or -count=1"},
		"contrib-dropped":         {`-skip '^TestTerraformLifecycle$' ./...`, "-skip '^TestTerraformLifecycle$' ./s", "must race each contrib module once"},
		"contrib-everywhere":      {"turn || continue", "true", "in more than one shard"},
		"contrib-lifecycle-rows":  {`-skip '^TestTerraformLifecycle$' ./...`, "./...", "must race each contrib module once"},
		"contrib-no-race":         {`-C "$(dirname "$mod")" test -race`, `-C "$(dirname "$mod")" test`, "without -race or -count=1"},
		"load-rows-dropped":       {"-run '^TestServeLoad$' ./cmd/cloudemu", "-run '^TestServeNet$' ./cmd/cloudemu", "with the load rows"},
		"load-rows-skipped":       {`CLOUDEMU_SERVE="" CLOUDEMU_SERVE_RACE=1`, "CLOUDEMU_SERVE_RACE=1", "with the load rows"},
		"load-rows-no-race":       {"CLOUDEMU_SERVE_RACE=1 ", "", "with the load rows"},
		"every-shard-whole-tree":  {"go list ./... | mine", "go list ./...", "every package in exactly one shard"},
		"part-of-the-tree":        {"go list ./... | mine", "go list ./cmd/cloudemu | mine", "every package in exactly one shard"},
		"a-shard-left-out":        {"% total + 1)) = ", "% total)) = ", "must race each contrib module once"},
		"subset-at-night":         {`"${AFTERNOON:-}" != true`, `"${AFTERNOON:-}" = x`, "every package in exactly one shard"},
		"release-without-load":    {`= "$total" ]; then load_rows; fi`, `= 0 ]; then load_rows; fi`, "to master must run the load rows"},
		"release-load-everywhere": {` && [ "$shard" = "$total" ]; then load_rows`, `; then load_rows`, "to master must run the load rows"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wf := readCI(t, path)
			editJob(&wf, raceJobName, func(j *ciJob) {
				editRunSteps(j, "go test -race", func(st *ciStep) {
					if !strings.Contains(st.Run, tc.from) {
						t.Fatalf("the Race step has no %q", tc.from)
					}

					st.Run = strings.Replace(st.Run, tc.from, tc.to, 1)
				})
			})

			if p := checkRace(t, wf); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}

// TestRaceShardsCatches proves the guard on breaks of the shard choice.
func TestRaceShardsCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	classifier := func(from, to string) func(wf *ciWorkflow) {
		return func(wf *ciWorkflow) {
			editJob(wf, changesJobName, func(j *ciJob) {
				editRunSteps(j, classifierStep, func(st *ciStep) {
					if !strings.Contains(st.Run, from) {
						t.Fatalf("the classifier has no %q", from)
					}

					st.Run = strings.Replace(st.Run, from, to, 1)
				})
			})
		}
	}

	for name, tc := range map[string]struct {
		mutate func(wf *ciWorkflow)
		want   string
	}{
		"fixed-matrix": {func(wf *ciWorkflow) {
			editJob(wf, raceJobName, func(j *ciJob) { j.Strategy.Matrix["shard"] = []any{1, 2, 3, 4} })
		}, "from the classifier"},
		"afternoon-all-shards": {classifier("[1, 2, 3, 4]'; else", "[1, 2, 3, 4, 5]'; else"), "in the afternoon"},
		"tree-few-shards":      {classifier(", 9, 10]'", ", 9]'"), "on schedule"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wf := readCI(t, path)
			tc.mutate(&wf)

			if p := checkRace(t, wf); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
