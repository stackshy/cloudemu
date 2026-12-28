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
// the strategy values GitHub gives it, vets and tests every package of
// go list ./... in exactly one shard. Every go test command of the workflow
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

	list := filepath.Join(t.TempDir(), "packages")
	if err := os.WriteFile(list, []byte(strings.Join(all, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tested := map[string][]int{}

	for i := range shards {
		r := stepRun{
			script: st.Run,
			exprs: map[string]string{
				"strategy.job-index": strconv.Itoa(i), "strategy.job-total": strconv.Itoa(len(shards)),
				"matrix.shard": shards[i],
			},
			dir:   t.TempDir(),
			tools: map[string]string{"go": `if [ "$1" = list ]; then cat ` + shellQuote(list) + `; fi`},
		}.run(t)

		if r.code != 0 {
			out = append(out, fmt.Sprintf("shard %d/%d fails: %s", i+1, len(shards), r.output))

			continue
		}

		vet, test, flags := shardCalls(r.calls)
		if len(flags) > 0 {
			out = append(out, fmt.Sprintf("shard %d/%d runs go vet or go test with %v, which shardFlags does not list", i+1, len(shards), flags))
		}

		if !slices.Equal(vet, test) {
			out = append(out, fmt.Sprintf("shard %d/%d vets %d and tests %d packages, want the same", i+1, len(shards), len(vet), len(test)))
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

// shardFlags are the flags the vet and test commands of a shard may have. Any
// other could leave tests out or keep a result.
func shardFlags() []string {
	return []string{"-count=1", "-vet=off", "-ldflags=-w", "-coverprofile=coverage.out"}
}

// shardCalls returns the packages one shard vets and tests, sorted, and the
// flags shardFlags does not list.
func shardCalls(calls []string) (vet, test, flags []string) {
	for _, c := range calls {
		f := strings.Fields(c)
		if len(f) < 2 || f[0] != "go" {
			continue
		}

		var pkgs []string

		for _, a := range f[2:] {
			if f[1] == "vet" || f[1] == "test" {
				if strings.HasPrefix(a, "-") && !slices.Contains(shardFlags(), a) {
					flags = append(flags, a)
				}
			}

			if !strings.HasPrefix(a, "-") {
				pkgs = append(pkgs, a)
			}
		}

		switch f[1] {
		case "vet":
			vet = append(vet, pkgs...)
		case "test":
			test = append(test, pkgs...)
		}
	}

	slices.Sort(vet)
	slices.Sort(test)

	return vet, test, flags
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
		"vet-one-shard": {func(wf *ciWorkflow) {
			editJob(wf, testLegName, func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, "go vet $pkgs", "go vet ./cmd/cloudemu", 1) })
			})
		}, "want the same"},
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
