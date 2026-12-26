package archguard

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fakeGoList prints the import path of every package argument of go list,
// as if each held tests, nine packages for ./..., and logs nothing else. With -C <dir> the paths are
// under example.com/m/<dir>. For the load rows it also prints the variables
// that decide whether they start a serve and build it with -race.
const fakeGoList = `mod=example.com/m
case "$*" in *TestServeLoad*) echo "load rows: CLOUDEMU_SERVE=$CLOUDEMU_SERVE CLOUDEMU_SERVE_RACE=$CLOUDEMU_SERVE_RACE." ;; esac
if [ "$1" = -C ]; then mod="$mod/$2"; shift 2; fi
if [ "$1" = list ]; then
  for a in "$@"; do case "$a" in ./...) for i in 1 2 3 4 5 6 7 8 9; do echo "$mod/p$i"; done ;; ./*) echo "$mod/${a#./}" ;; esac; done
fi`

// contribRaceSkip is how the Race step leaves the tofu lifecycle rows out of
// a contrib module's race run: Contrib (terraform) runs them.
const contribRaceSkip = "-skip ^TestTerraformLifecycle$"

// TestGuardRaceOnChangedPackages runs the Race step on a pull request that
// changes a package, a root-level file, a package of a contrib module, a
// contrib directory without a go.mod and a testdata file: it must race-test
// the changed root-module packages, with -race and -count=1, and the changed
// packages of the contrib module in its own directory, without the tofu
// lifecycle rows, and leave testdata out. It must also run the load rows on a
// race-built serve. Nightly and on manual dispatch it must race-test the whole
// tree. The step runs once per shard, and no package or command may be in no
// shard or in two.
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

	var out []string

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

	exprs := map[string]string{"github.event_name": "pull_request"}

	r := runRaceShards(t, j, stepRun{script: st.Run, exprs: exprs, dir: dir,
		env: map[string]string{"BASE_SHA": ids[0], "CLOUDEMU_SERVE": "guards"}, tools: map[string]string{"go": fakeGoList}})
	if r.code != 0 {
		return append(out, fmt.Sprintf("the Race step fails on a pull request: %s", r.output))
	}

	raced := racedPackages(r.calls)

	for _, p := range []string{"example.com/m/b", "example.com/m/."} {
		if !slices.Contains(raced, p) {
			out = append(out, fmt.Sprintf("the Race step does not race-test changed package %s on a pull request; it tests %v", p, raced))
		}
	}

	for _, p := range raced {
		if strings.Contains(p, "contrib/") || strings.Contains(p, "testdata") || p == "example.com/m/a" {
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

	for _, event := range []string{"schedule", "workflow_dispatch"} {
		exprs["github.event_name"] = event

		r := runRaceShards(t, j, stepRun{script: st.Run, exprs: exprs, dir: dir, env: map[string]string{"CLOUDEMU_SERVE": "guards"},
			tools: map[string]string{"go": fakeGoList}})

		raced := racedPackages(r.calls)
		slices.Sort(raced)

		if want := treePackages(); r.code != 0 || !slices.Equal(raced, want) || !allNightlyRuns(r.calls) {
			out = append(out, fmt.Sprintf("on %s the Race step must run %q with every package in exactly one shard, ran %v", event,
				nightlyRaceRun, r.calls))
		}
	}

	return out
}

// runRaceShards runs the step for every shard of the job's matrix with the
// strategy values GitHub gives it, and joins the calls and the output.
func runRaceShards(t *testing.T, j ciJob, st stepRun) result {
	t.Helper()

	shards := matrixValues(j.Strategy.Matrix["shard"])
	if len(shards) == 0 {
		return result{code: 1, output: "the Race matrix lists no shard"}
	}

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

	for i := range 9 {
		out = append(out, "example.com/m/p"+strconv.Itoa(i+1))
	}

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
		"no-race":          {"go test -race -count=1 -timeout 40m $pkgs", "go test -count=1 -timeout 40m $pkgs", "does not race-test"},
		"contrib-dropped": {`go -C "contrib/$m" test -race -count=1 -timeout 40m -skip '^TestTerraformLifecycle$' $mpkgs`, "true",
			"does not race-test changed contrib package contrib/x"},
		"contrib-no-race":          {`go -C "contrib/$m" test -race -count=1`, `go -C "contrib/$m" test -count=1`, "without -race or -count=1"},
		"contrib-lifecycle-rows":   {`-skip '^TestTerraformLifecycle$' $mpkgs`, "$mpkgs", "without " + contribRaceSkip},
		"contrib-testdata":         {`"contrib/$m/*.go" | awk '!/\/testdata\//'`, `"contrib/$m/*.go" | cat`, "did not change"},
		"contrib-no-gomod":         {`[ -f "contrib/$m/go.mod" ] || continue`, "true", "which has no go.mod"},
		"load-rows-dropped":        {"-run '^TestServeLoad$' ./cmd/cloudemu", "-run '^TestServeNet$' ./cmd/cloudemu", "race-built serve"},
		"load-rows-skipped":        {`CLOUDEMU_SERVE="" CLOUDEMU_SERVE_RACE=1`, "CLOUDEMU_SERVE_RACE=1", "race-built serve"},
		"every-shard-all-packages": {"$changed | mine)", "$changed)", "in more than one shard"},
		"every-shard-whole-tree":   {"go list ./... | mine", "go list ./...", "every package in exactly one shard"},
		"a-shard-left-out":         {"% total + 1)) = ", "% total + 2)) = ", "race-built serve"},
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
