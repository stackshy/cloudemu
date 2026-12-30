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

// fakeGoList prints the import path of every package argument of go list,
// as if each held tests, twelve packages for ./..., more than there are shards, and logs nothing else. The
// changed package without tests is drv, and only the tests of user import it. With -C <dir> the paths are
// under example.com/m/<dir>. For the load rows it also prints the variables
// that decide whether they start a serve and build it with -race.
const fakeGoList = `mod=example.com/m
case "$*" in *TestServeLoad*) echo "load rows: CLOUDEMU_SERVE=$CLOUDEMU_SERVE CLOUDEMU_SERVE_RACE=$CLOUDEMU_SERVE_RACE." ;; esac
if [ "$1" = -C ]; then mod="$mod/$2"; shift 2; fi
case "$1 $*" in
  "list "*"not .TestGoFiles"*) echo "$mod/drv"; exit ;;
  "list "*.TestImports*) echo "$mod/user fmt $mod/drv"; echo "$mod/other fmt"; exit ;;
esac
if [ "$1" = list ]; then
  for a in "$@"; do case "$a" in ./...) for i in 1 2 3 4 5 6 7 8 9 10 11 12; do echo "$mod/p$i"; done ;; ./*) echo "$mod/${a#./}" ;; esac; done
fi`

// contribRaceSkip is how the Race step leaves the tofu lifecycle rows out of
// a contrib module's race run: Contrib (terraform) runs them.
const contribRaceSkip = "-skip ^TestTerraformLifecycle$"

// raceShardMatrix is the shard list of the Race matrix: the classifier's
// answer, and every shard when it gave none.
const raceShardMatrix = "${{ fromJSON(needs.changes.outputs.race_shards || '[1, 2, 3, 4, 5, 6, 7, 8, 9, 10]') }}"

// raceManyDirs is a number of changed package directories that needs every
// Race shard.
const raceManyDirs = 60

// TestGuardRaceOnChangedPackages runs the Race step on a pull request that
// changes a package, a root-level file, a package of a contrib module, a
// contrib directory without a go.mod and a testdata file: it must race-test
// the changed root-module packages, with -race and -count=1 and no filter, and
// for one without tests the packages whose tests import it, and the changed
// packages of the contrib module in its own directory, without the tofu
// lifecycle rows, and leave testdata out. It must also run the load rows on a
// race-built serve. Nightly and on manual dispatch it must race-test the whole
// tree, and on a pull request to master the load rows too, so a release races all
// a push does. The step runs once per shard, for the 4 shards the classifier picks
// for a small change and the 10 for the whole tree or a change across many
// directories, and no package or command may be in no shard or in two.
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

	if !fullHistory(j) {
		out = append(out, fmt.Sprintf("%q must check out with fetch-depth: 0 to diff the PR with its base", raceJobName))
	}

	dir, ids := gitRepo(t,
		map[string]string{"go.mod": "module example.com/m\n", "root.go": "package m", "a/a.go": "package a", "b/b.go": "package b",
			"contrib/x/go.mod": "module example.com/m/contrib/x\n", "contrib/x/x.go": "package x", "contrib/x/s/s.go": "package s",
			"contrib/x/testdata/t.go": "package t", "contrib/y/y.go": "package y", "a/testdata/t.go": "package t"},
		map[string]string{"root.go": "package m // changed", "b/b.go": "package b // changed", "contrib/x/x.go": "package x // changed",
			"contrib/x/testdata/t.go": "package t // changed", "contrib/y/y.go": "package y // changed",
			"a/testdata/t.go": "package t // changed"})

	for _, shards := range [][]string{few, many} {
		r := runRaceShards(t, shards, stepRun{script: st.Run, exprs: map[string]string{"github.event_name": "pull_request"}, dir: dir,
			env: map[string]string{"BASE_SHA": ids[0], "CLOUDEMU_SERVE": "guards"}, tools: map[string]string{"go": fakeGoList}})
		out = append(out, checkPullRequestRace(r)...)
	}

	// A change that is not of the shared stores or workers: its changed packages,
	// all of them in the one shard it gets, and not the fixed subset.
	r := runRaceShards(t, []string{"1"}, stepRun{script: st.Run, exprs: map[string]string{"github.event_name": "pull_request"}, dir: dir,
		env: map[string]string{"BASE_SHA": ids[0], "CLOUDEMU_SERVE": "guards", "SUBSET": "false"}, tools: map[string]string{"go": fakeGoList}})
	if raced := racedPackages(r.calls); r.code != 0 || !slices.Contains(raced, "example.com/m/b") || !slices.Contains(raced, "example.com/m/.") ||
		slices.ContainsFunc(r.calls, func(c string) bool { return strings.Contains(c, "TestServeLoad") }) {
		out = append(out, fmt.Sprintf("without the fixed subset the Race step must race-test exactly the changed packages, ran %v", r.calls))
	}

	out = append(out, checkPushRace(t, st, dir, ids[0])...)

	if want := "${{ needs.changes.outputs.race_subset }}"; st.Env["SUBSET"] != want {
		out = append(out, fmt.Sprintf("the Race step may leave its fixed subset out only when the selection says so: SUBSET must be %s, got %q", want, st.Env["SUBSET"]))
	}

	if st.Env["BASE_REF"] != "${{ github.base_ref }}" {
		out = append(out, fmt.Sprintf("the Race step must know the branch it merges into, got BASE_REF=%q", st.Env["BASE_REF"]))
	}

	// The full run of the afternoon: the fixed subset, and the load rows once.
	want := "${{ github.event.schedule == '" + afternoon + "' }}"
	if st.Env["AFTERNOON"] != want {
		out = append(out, fmt.Sprintf("the Race step must know the run of the afternoon: AFTERNOON must be %s, got %q", want, st.Env["AFTERNOON"]))
	}

	r = runRaceShards(t, few, stepRun{script: st.Run, exprs: map[string]string{"github.event_name": "schedule"}, dir: dir,
		env: map[string]string{"CLOUDEMU_SERVE": "guards", "AFTERNOON": "true", "BASE_SHA": "", "BASE_REF": "", "SUBSET": "", "CLOUDS": ""}, tools: map[string]string{"go": fakeGoList}})
	if len(checkLoadRace(r)) > 0 || r.code != 0 || len(loadRuns(r.calls)) != 1 || allNightlyRuns(r.calls) {
		out = append(out, fmt.Sprintf("in the afternoon the Race step must run its fixed subset with the load rows, ran %v", r.calls))
	}

	// A pull request to master races the whole tree, like the night run.
	for event, base := range map[string]string{"schedule": "", "workflow_dispatch": "", "pull_request": "master"} {
		r := runRaceShards(t, many, stepRun{script: st.Run, exprs: map[string]string{"github.event_name": event}, dir: dir,
			env: map[string]string{"CLOUDEMU_SERVE": "guards", "BASE_REF": base, "BASE_SHA": ids[0], "AFTERNOON": "false"}, tools: map[string]string{"go": fakeGoList}})

		raced := racedPackages(r.calls)
		slices.Sort(raced)

		if base == "master" {
			loads := loadRuns(r.calls)
			if len(checkLoadRace(r)) > 0 || len(loads) != 1 {
				out = append(out, "a pull request to master must run the load rows on a race-built serve once, like a push")
			}

			r.calls = slices.DeleteFunc(r.calls, func(c string) bool { return slices.Contains(loads, c) })
		}

		if want := treePackages(); r.code != 0 || !slices.Equal(raced, want) || !allNightlyRuns(r.calls) {
			out = append(out, fmt.Sprintf("on %s the Race step must run %q with every package in exactly one shard, ran %v", event,
				nightlyRaceRun, r.calls))
		}
	}

	return out
}

// checkPushRace wants a push to race what it changes since the commit before it,
// and a run that asks for changed packages without a base to be red.
func checkPushRace(t *testing.T, st ciStep, dir, base string) []string {
	t.Helper()

	var out []string

	if want := queueBase + "github.event.pull_request.base.sha || github.event.before }}"; st.Env["BASE_SHA"] != want {
		out = append(out, fmt.Sprintf("the Race step must know the commit before a push: BASE_SHA must be %s, got %q", want, st.Env["BASE_SHA"]))
	}

	run := func(event, base, subset string) result {
		return runRaceShards(t, []string{"1"}, stepRun{script: st.Run, exprs: map[string]string{"github.event_name": event}, dir: dir,
			env: map[string]string{"BASE_SHA": base, "CLOUDEMU_SERVE": "guards", "SUBSET": subset}, tools: map[string]string{"go": fakeGoList}})
	}

	if r := run("push", base, "false"); r.code != 0 || !slices.Contains(racedPackages(r.calls), "example.com/m/b") {
		out = append(out, fmt.Sprintf("on a push the Race step must race-test the changed packages, ran %v", r.calls))
	}

	for _, event := range []string{"push", "pull_request", queueEvent} {
		for _, subset := range []string{"false", "true", ""} {
			if r := run(event, "", subset); r.code == 0 {
				out = append(out, fmt.Sprintf("on %s with race_subset=%q the Race step is green without a base commit", event, subset))
			}
		}
	}

	return out
}

// loadRuns are the calls that run the load rows.
func loadRuns(calls []string) []string {
	return slices.DeleteFunc(slices.Clone(calls), func(c string) bool { return !strings.Contains(c, "TestServeLoad") })
}

// checkPullRequestRace checks what every shard of the Race step together ran
// on the pull request of checkRace.
func checkPullRequestRace(r result) []string {
	if r.code != 0 {
		return []string{fmt.Sprintf("the Race step fails on a pull request: %s", r.output)}
	}

	var out []string

	raced := racedPackages(r.calls)

	for _, p := range []string{"example.com/m/b", "example.com/m/."} {
		if !slices.Contains(raced, p) {
			out = append(out, fmt.Sprintf("the Race step does not race-test changed package %s on a pull request; it tests %v", p, raced))
		}
	}

	if !slices.Contains(raced, "example.com/m/user") {
		out = append(out, "the Race step does not race-test the package whose tests import a changed package without tests")
	}

	for _, c := range r.calls {
		if strings.Contains(c, " test ") && strings.Contains(c, " example.com/m/") && !strings.HasPrefix(c, "go -C ") && filtersTests(c) {
			out = append(out, fmt.Sprintf("the Race step filters the tests of the changed packages: %q", c))
		}
	}

	for _, p := range raced {
		if strings.Contains(p, "contrib/") || strings.Contains(p, "testdata") || p == "example.com/m/a" || p == "example.com/m/other" {
			out = append(out, fmt.Sprintf("the Race step race-tests %s, which the pull request did not change as a root package", p))
		}
	}

	out = append(out, checkContribRace(r.calls)...)
	out = append(out, checkLoadRace(r)...)

	for _, c := range r.calls {
		if (strings.HasPrefix(c, "go test") || strings.HasPrefix(c, "go -C ") && strings.Contains(c, " test ")) &&
			(!strings.Contains(c, " -race") || !strings.Contains(c, " -count=1")) {
			out = append(out, fmt.Sprintf("the Race step runs %q without -race or -count=1", c))
		}
	}

	for _, c := range repeated(r.calls) {
		if strings.Contains(c, " test ") {
			out = append(out, fmt.Sprintf("the Race step runs %q in more than one shard", c))
		}
	}

	return out
}

// raceShardLists wants the Race matrix to take its shards from the
// classifier, and returns the shards the classifier picks for a small and
// for a wide change: few for a pull request with one changed package and for
// a push, which runs only the fixed subset, many for a pull request that
// changes raceManyDirs packages, the nightly run and a manual dispatch.
func raceShardLists(t *testing.T, wf ciWorkflow, j ciJob) (few, many []string, out []string) {
	t.Helper()

	if got := fmt.Sprint(j.Strategy.Matrix["shard"]); got != raceShardMatrix {
		return nil, nil, []string{fmt.Sprintf("the Race matrix must take its shards from the classifier, %s, got %s", raceShardMatrix, got)}
	}

	_, st := runStepOf(t, wf, changesJobName, classifierStep)
	wide := map[string]string{}

	for i := range raceManyDirs {
		wide[fmt.Sprintf("p%d/x.go", i)] = "package x"
	}

	smallDir, small := gitRepo(t, map[string]string{"base.txt": "base"}, map[string]string{"a/a.go": "package a"})
	wideDir, large := gitRepo(t, map[string]string{"base.txt": "base"}, wide)

	few = shardList(classify(t, st, smallDir, "pull_request", small[0], small[1])["race_shards"])
	many = shardList(classify(t, st, wideDir, "pull_request", large[0], large[1])["race_shards"])

	if len(few) != 4 || len(many) != 10 {
		out = append(out, fmt.Sprintf("the classifier must give 4 Race shards for one changed package and 10 for %d, got %v and %v",
			raceManyDirs, few, many))
	}

	for event, want := range map[string][]string{"push": few, "schedule": many, "workflow_dispatch": many} {
		if got := shardList(classify(t, st, smallDir, event, small[0], small[1])["race_shards"]); !slices.Equal(got, want) {
			out = append(out, fmt.Sprintf("the classifier gives the Race shards %v on %s, want %v", got, event, want))
		}
	}

	if got := shardList(classify(t, st, wideDir, "push", large[0], large[1])["race_shards"]); !slices.Equal(got, many) {
		out = append(out, fmt.Sprintf("the classifier gives the Race shards %v on a push of %d packages, want %v", got, raceManyDirs, many))
	}

	st.Env = map[string]string{"AFTERNOON": "true"}
	if got := shardList(classify(t, st, smallDir, "schedule", small[0], small[1])["race_shards"]); !slices.Equal(got, few) {
		out = append(out, fmt.Sprintf("the classifier gives the Race shards %v in the afternoon, want %v", got, few))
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
		return []string{"the Race step does not run TestServeLoad of ./cmd/cloudemu on a race-built serve on a pull request " +
			"(CLOUDEMU_SERVE_RACE=1 without CLOUDEMU_SERVE=guards)"}
	}

	return nil
}

// checkContribRace wants the changed package of contrib/x race-tested by one
// go -C contrib/x test -race call without the tofu lifecycle rows, and
// nothing else of contrib/x or of contrib/y (no go.mod) raced.
func checkContribRace(calls []string) []string {
	var (
		out    []string
		raced  []string
		prefix = "go -C contrib/x test "
	)

	for _, c := range calls {
		switch {
		case strings.HasPrefix(c, prefix):
			if !strings.Contains(c, " "+contribRaceSkip+" ") {
				out = append(out, fmt.Sprintf("the Race step runs %q without %s: the tofu lifecycle rows are slow and "+
					"Contrib (terraform) runs them", c, contribRaceSkip))
			}

			for _, a := range strings.Fields(strings.TrimPrefix(c, prefix)) {
				if strings.HasPrefix(a, "example.com/") {
					raced = append(raced, a)
				}
			}
		case strings.HasPrefix(c, "go -C contrib/y "):
			out = append(out, fmt.Sprintf("the Race step runs %q in contrib/y, which has no go.mod", c))
		}
	}

	if !slices.Contains(raced, "example.com/m/contrib/x/.") {
		out = append(out, fmt.Sprintf("the Race step does not race-test changed contrib package contrib/x on a pull request; "+
			"it tests %v there", raced))
	}

	for _, p := range raced {
		if p != "example.com/m/contrib/x/." {
			out = append(out, fmt.Sprintf("the Race step race-tests %s, which the pull request did not change", p))
		}
	}

	return out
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
		"fixed-list-only":  {"go test -race -count=1 -timeout 40m $pkgs", "true", "does not race-test changed package example.com/m/b"},
		"contrib-included": {`awk '!/^contrib\// && !/\/testdata\//'`, "cat", "which the pull request did not change"},
		"changed-filtered": {"go test -race -count=1 -timeout 40m $pkgs", "go test -race -count=1 -short -run TestConcurrent $pkgs",
			"filters the tests of the changed packages"},
		"untested-dropped":     {`$i in u`, `$i in none`, "whose tests import a changed package without tests"},
		"no-race":              {"go test -race -count=1 -timeout 40m $pkgs", "go test -count=1 -timeout 40m $pkgs", "does not race-test"},
		"green-without-a-base": {"so the changed packages are not known\"\n  exit 1", "so the changed packages are not known\"", "green without a base commit"},
		"contrib-dropped": {`go -C "contrib/$m" test -race -count=1 -timeout 40m -skip '^TestTerraformLifecycle$' $mpkgs`, "true",
			"does not race-test changed contrib package contrib/x"},
		"contrib-no-race":          {`go -C "contrib/$m" test -race -count=1`, `go -C "contrib/$m" test -count=1`, "without -race or -count=1"},
		"contrib-lifecycle-rows":   {`-skip '^TestTerraformLifecycle$' $mpkgs`, "$mpkgs", "without " + contribRaceSkip},
		"contrib-testdata":         {`"contrib/$m/*.go" | awk '!/\/testdata\//'`, `"contrib/$m/*.go" | cat`, "did not change"},
		"contrib-no-gomod":         {`[ -f "contrib/$m/go.mod" ] || continue`, "true", "which has no go.mod"},
		"load-rows-dropped":        {"-run '^TestServeLoad$' ./cmd/cloudemu", "-run '^TestServeNet$' ./cmd/cloudemu", "race-built serve"},
		"load-rows-skipped":        {`CLOUDEMU_SERVE="" CLOUDEMU_SERVE_RACE=1`, "CLOUDEMU_SERVE_RACE=1", "race-built serve"},
		"every-shard-all-packages": {"print $1 }' | mine)", "print $1 }')", "in more than one shard"},
		"every-shard-whole-tree":   {"go list ./... | mine", "go list ./...", "every package in exactly one shard"},
		"a-shard-left-out":         {"% total + 1)) = ", "% total + 2)) = ", "race-built serve"},
		"subset-left-out":          {`[ "${SUBSET:-}" = false ]`, "true", "race-built serve"},
		"changed-left-out":         {`if [ -n "$pkgs" ]; then`, `if [ -n "$pkgs" ] && [ -z "${SUBSET:-}" ]; then`, "exactly the changed packages"},
		"release-without-load":     {`= "$total" ]; then load_rows; fi`, `= 0 ]; then load_rows; fi`, "to master must run the load rows"},
		"release-load-everywhere":  {` && [ "$shard" = "$total" ]; then load_rows`, `; then load_rows`, "to master must run the load rows"},
		"load-rows-no-race":        {"CLOUDEMU_SERVE_RACE=1 ", "", "race-built serve"},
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
		"every-change-all-shards": {classifier(`-gt 40 ]`, `-ge 0 ]`), "4 Race shards for one changed package"},
		"wide-change-few-shards":  {classifier(`-gt 40 ]`, `-gt 4000 ]`), "10 for 60"},
		"nightly-few-shards":      {classifier(`schedule*|workflow_dispatch*) race_shards "$many"`, `schedule*|workflow_dispatch*) race_shards "$few"`), "on schedule"},
		"no-answer-on-push":       {classifier(`then race_shards_of "$files"; else`, `then :; else`), "on push"},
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
