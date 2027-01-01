package archguard

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// goTestCmd finds a go test command in a run script.
var goTestCmd = regexp.MustCompile(`(^|[\s;(|&])go test( |$)`)

// TestGuardShardsCoverEveryPackage keeps the Test shards whole: the matrix
// lists the shards 1..n, and the vet and test step, run for every shard with
// the strategy values GitHub gives it, tests every package of go list ./... in
// exactly one shard, with -vet=all, which runs every check of go vet on it,
// also on a package without tests. Every go test command of the workflow
// runs with -count=1, so no guard passes from a test cache that cannot see
// the files it reads.
func TestGuardShardsCoverEveryPackage(t *testing.T) {
	t.Parallel()

	wf := readCI(t, filepath.Join(repo(t).root, ciFile))

	for _, p := range checkShards(t, wf, goListAll(t)) {
		t.Error(p)
	}
}

// goListAll is go list ./... of the root module.
func goListAll(t *testing.T) []string {
	t.Helper()

	cmd := exec.Command("go", "list", "./...")
	cmd.Dir = repo(t).root

	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list ./...: %v", err)
	}

	return strings.Fields(string(out))
}

func checkShards(t *testing.T, wf ciWorkflow, all []string) []string {
	t.Helper()

	out := checkCountOne(wf)

	id := jobByName(wf, testLegName)
	if id == "" {
		return append(out, fmt.Sprintf("no job named %q", testLegName))
	}

	j := wf.Jobs[id]
	shards := matrixValues(j.Strategy.Matrix["shard"])

	for i, s := range shards {
		if s != strconv.Itoa(i+1) {
			return append(out, fmt.Sprintf("the Test matrix must list the shards 1..n in order, got %v", shards))
		}
	}

	if len(shards) == 0 {
		return append(out, "the Test matrix lists no shard")
	}

	_, st := runStepOf(t, wf, testLegName, "go test")

	if st.Env["TESTS"] != shardTests {
		out = append(out, fmt.Sprintf("the shards must take their packages from TESTS=%s, got %q", shardTests, st.Env["TESTS"]))
	}

	out = append(out, checkSkip(testLegName, st)...)

	// The whole tree, and a selection of a pull request with fewer shards.
	out = append(out, runShards(t, st, "./...", shards, all)...)

	some := all[:min(len(all), selectedPackages)]

	return append(out, runShards(t, st, strings.Join(some, " "), shards[:min(len(shards), 2)], some)...)
}

// shardTests is where the shards get their packages: the selection, or the
// whole tree when it left nothing out.
const shardTests = "${{ needs.changes.outputs.tests || './...' }}"

// selectedPackages is the size of the selection checkShards tries.
const selectedPackages = 70

// runShards runs the step for each shard with TESTS=tests, which go list
// resolves to all, and wants each package in exactly one shard.
func runShards(t *testing.T, st ciStep, tests string, shards, all []string) []string {
	t.Helper()

	var out []string

	list := filepath.Join(t.TempDir(), "packages")
	if err := os.WriteFile(list, []byte(strings.Join(all, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	goTool := `if [ "$1" = list ]; then shift; [ "$*" = ` + shellQuote(tests) + ` ] && cat ` + shellQuote(list) + `; fi`

	tested := map[string][]int{}

	for i := range shards {
		// Not a full run and a full run: coverage may not decide what is tested.
		cover := ""
		if tests == "./..." {
			cover = "-coverprofile=coverage.out"
		}

		r := stepRun{
			script: st.Run,
			exprs: map[string]string{
				"strategy.job-index": strconv.Itoa(i), "strategy.job-total": strconv.Itoa(len(shards)),
				"matrix.shard": shards[i],
			},
			dir:   t.TempDir(),
			env:   map[string]string{"TESTS": tests, "SKIP": shardSkip, "COVER": cover},
			tools: map[string]string{"go": goTool},
		}.run(t)

		if r.code != 0 {
			out = append(out, fmt.Sprintf("shard %d/%d fails: %s", i+1, len(shards), r.output))

			continue
		}

		test, problems := shardCalls(r.calls)
		for _, p := range problems {
			out = append(out, fmt.Sprintf("shard %d/%d %s", i+1, len(shards), p))
		}

		for _, p := range test {
			tested[p] = append(tested[p], i+1)
		}
	}

	for _, p := range all {
		if n := len(tested[p]); n != 1 {
			out = append(out, fmt.Sprintf("package %s is tested in shards %v, want exactly one", p, tested[p]))
		}
	}

	return out
}

// vetFlag makes go test run every check of go vet on the packages it tests.
const vetFlag = "-vet=all"

// shardSkip is the -skip pattern runShards gives the step.
const shardSkip = "TestLeftOut"

// shardFlags are the flags the test command of a shard may have. Any other
// could leave tests or checks out or keep a result.
func shardFlags() []string {
	return []string{"-count=1", vetFlag, "-ldflags=-w", "-coverprofile=coverage.out"}
}

// shardCalls returns the packages one shard tests, and what is wrong with its
// commands: a go test without vetFlag, with a flag shardFlags does not list or
// with another -skip pattern than the one the step was given.
func shardCalls(calls []string) (test, problems []string) {
	for _, c := range calls {
		f := strings.Fields(c)
		if len(f) < 2 || f[0] != "go" || f[1] != "test" {
			continue
		}

		if !slices.Contains(f, vetFlag) {
			problems = append(problems, "runs go test without "+vetFlag)
		}

		for i, a := range f[2:] {
			switch {
			case a == "-skip" && i+3 < len(f) && f[i+3] == shardSkip, a == shardSkip && f[i+1] == "-skip":
			case !strings.HasPrefix(a, "-"):
				test = append(test, a)
			case !slices.Contains(shardFlags(), a):
				problems = append(problems, fmt.Sprintf("runs go test with %s, which shardFlags does not list", a))
			}
		}
	}

	return test, problems
}

// checkCountOne wants -count=1 on every go test command of the workflow.
func checkCountOne(wf ciWorkflow) []string {
	var out []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		for _, st := range wf.Jobs[id].Steps {
			for _, line := range strings.Split(st.Run, "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "#") || !goTestCmd.MatchString(line) {
					continue
				}

				if !strings.Contains(line, " -count=1") {
					out = append(out, fmt.Sprintf("%s: step %q runs go test without -count=1: %s", id, st.Name, line))
				}
			}
		}
	}

	return out
}

// TestShardsCoverEveryPackageCatches proves the shard guard on the real
// workflow and on breaks of it.
func TestShardsCoverEveryPackageCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)
	all := goListAll(t)

	if p := checkShards(t, readCI(t, path), all); len(p) > 0 {
		t.Fatalf("the real workflow fails: %v", p)
	}

	// The matrix is the one source of the shard count: changing it alone
	// keeps every package in exactly one shard.
	wf := readCI(t, path)
	editJob(&wf, testLegName, func(j *ciJob) { j.Strategy.Matrix["shard"] = []any{1, 2, 3, 4, 5} })

	if p := checkShards(t, wf, all); len(p) > 0 {
		t.Fatalf("five shards fail: %v", p)
	}

	for name, tc := range map[string]struct {
		mutate func(wf *ciWorkflow)
		want   string
	}{
		"five-shards-hard-coded-six": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, "total=${{ strategy.job-total }}", "total=6", 1)
				})
				j.Strategy.Matrix["shard"] = []any{1, 2, 3, 4, 5}
			})
		}, "want exactly one"},
		"selection-ignored": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Env["TESTS"] = "./server/..." })
			})
		}, "from TESTS="},
		"gap-in-matrix": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) { j.Strategy.Matrix["shard"] = []any{1, 2, 4} })
		}, "1..n in order"},
		"cached": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, "go test -count=1 ", "go test ", 1) })
			})
		}, "without -count=1"},
		"short": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, "go test -count=1", "go test -count=1 -short", 1) })
			})
		}, "which shardFlags does not list"},
		"skip-of-its-own": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, selectedSkip, " -skip TestGuard", 1) })
			})
		}, "runs go test with -skip"},
		"skip-without-the-selection": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Env["SKIP"] = "TestGuard" })
			})
		}, "only with SKIP from the selection"},
		"nothing-without-coverage": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = "[ -n \"$COVER\" ] || exit 0\n" + st.Run })
			})
		}, "want exactly one"},
		"vet-off": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, "-count=1 "+vetFlag, "-count=1 -vet=off", 1) })
			})
		}, "without " + vetFlag},
		"vet-some-checks": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, "-count=1 "+vetFlag, "-count=1", 1) })
			})
		}, "without " + vetFlag},
	} {
		t.Run(name, func(t *testing.T) {
			wf := readCI(t, path)
			tc.mutate(&wf)

			if p := checkShards(t, wf, all); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
