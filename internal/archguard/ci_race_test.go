package archguard

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeGoList prints the import path of every package argument of go list,
// as if each held tests, and logs nothing else.
const fakeGoList = `if [ "$1" = list ]; then
  for a in "$@"; do case "$a" in ./*) echo "example.com/m/${a#./}" ;; esac; done
fi`

// TestGuardRaceOnChangedPackages runs the Race step on a pull request that
// changes a package, a root-level file, a contrib module and a testdata
// file: it must race-test the changed root-module packages, with -race and
// -count=1, and leave contrib and testdata out. Nightly and on manual
// dispatch it must race-test the whole tree.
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
			"contrib/x/x.go": "package x", "a/testdata/t.go": "package t"},
		map[string]string{"root.go": "package m // changed", "b/b.go": "package b // changed", "contrib/x/x.go": "package x // changed",
			"a/testdata/t.go": "package t // changed"})

	exprs := map[string]string{"github.event_name": "pull_request"}

	r := stepRun{script: st.Run, exprs: exprs, dir: dir, env: map[string]string{"BASE_SHA": ids[0], "CLOUDEMU_SERVE": "guards"},
		tools: map[string]string{"go": fakeGoList}}.run(t)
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

	for _, c := range r.calls {
		if strings.HasPrefix(c, "go test") && (!strings.Contains(c, " -race") || !strings.Contains(c, " -count=1")) {
			out = append(out, fmt.Sprintf("the Race step runs %q without -race or -count=1", c))
		}
	}

	for _, event := range []string{"schedule", "workflow_dispatch"} {
		exprs["github.event_name"] = event

		r := stepRun{script: st.Run, exprs: exprs, dir: dir, env: map[string]string{"CLOUDEMU_SERVE": "guards"},
			tools: map[string]string{"go": fakeGoList}}.run(t)
		if r.code != 0 || !slices.Contains(r.calls, "go "+strings.TrimPrefix(nightlyRaceRun, "go ")) {
			out = append(out, fmt.Sprintf("on %s the Race step must run %s, ran %v", event, nightlyRaceRun, r.calls))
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
	} {
		t.Run(name, func(t *testing.T) {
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
