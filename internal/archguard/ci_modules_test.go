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

const tidyJobName = checksJobName

// runcheckModules are the contrib modules that run every test through runcheck
// in a step named contrib-<module>, so a skipped test (no Docker, say) or a
// lost one fails it. contrib/terraform has its own legs (checkTerraformCI).
func runcheckModules() []string {
	return []string{"dockerengine", "realengine", "server", "testcontainers"}
}

// TestGuardEveryModuleChecked keeps every Go module of the repository under
// CI: the Tidy step, run in a copy of the module layout with a fake go,
// tidies the root and every contrib module and fails when tidy changes a
// go.mod or go.sum; and every contrib module has a job, checked out with
// full history, whose steps build, vet, lint with --new-from-rev and test it
// on every run (no condition but matrix legs).
// Every module but contrib/terraform, whose legs run it, runs every test
// through runcheck.
func TestGuardEveryModuleChecked(t *testing.T) {
	t.Parallel()

	root := repo(t).root
	wf := readCI(t, filepath.Join(root, ciFile))

	mods, err := filepath.Glob(filepath.Join(root, "contrib", "*", "go.mod"))
	if err != nil || len(mods) == 0 {
		t.Fatalf("no contrib modules: %v", err)
	}

	var names []string
	for _, m := range mods {
		names = append(names, filepath.Base(filepath.Dir(m)))
	}

	for _, p := range checkModules(t, wf, names) {
		t.Error(p)
	}
}

func checkModules(t *testing.T, wf ciWorkflow, modules []string) []string {
	t.Helper()

	out := checkTidy(t, wf, modules)

	for _, m := range modules {
		out = append(out, checkModuleJob(wf, m)...)
	}

	return out
}

// checkTidy runs the Tidy step in a repository with the same modules: once
// clean, then once for each module with a go.sum tidy rewrites.
func checkTidy(t *testing.T, wf ciWorkflow, modules []string) []string {
	t.Helper()

	id := jobByName(wf, tidyJobName)
	if id == "" {
		return []string{fmt.Sprintf("no job named %q", tidyJobName)}
	}

	_, st := runStepOf(t, wf, tidyJobName, "go mod tidy")

	dirs := []string{"."}
	files := map[string]string{"go.mod": "module example.com/root\n", "go.sum": "root\n"}

	for _, m := range modules {
		dirs = append(dirs, "contrib/"+m)
		files["contrib/"+m+"/go.mod"] = "module example.com/" + m + "\n"
		files["contrib/"+m+"/go.sum"] = m + "\n"
	}

	// The fake go logs where it tidied and, in the module named by
	// DIRTY_MODULE, rewrites go.sum as an untidy module would.
	fakeGo := `if [ "$1 $2" = "mod tidy" ]; then
  echo "tidy $(basename "$PWD")" >> "$FAKE_LOG"
  if [ "$PWD" = "$DIRTY_MODULE" ]; then echo changed >> go.sum; fi
fi`

	var out []string

	for _, dirty := range append([]string{""}, dirs...) {
		repoDir, _ := gitRepo(t, files)

		env := map[string]string{"DIRTY_MODULE": "none"}
		if dirty != "" {
			real, err := filepath.EvalSymlinks(filepath.Join(repoDir, dirty))
			if err != nil {
				t.Fatal(err)
			}

			env["DIRTY_MODULE"] = real
		}

		r := stepRun{script: st.Run, dir: repoDir, env: env, tools: map[string]string{"go": fakeGo}}.run(t)

		switch {
		case dirty == "" && r.code != 0:
			out = append(out, fmt.Sprintf("the Tidy step fails on tidy modules: %s", r.output))
		case dirty != "" && r.code == 0:
			out = append(out, fmt.Sprintf("the Tidy step passes when go mod tidy changes %s/go.sum", dirty))
		}

		if dirty == "" {
			out = append(out, tidiedAll(r.calls, repoDir, modules)...)
		}
	}

	return out
}

// tidiedAll wants a tidy call in the root and in every contrib module.
func tidiedAll(calls []string, repoDir string, modules []string) []string {
	want := append([]string{filepath.Base(repoDir)}, modules...)

	var out []string

	for _, m := range want {
		if !slices.Contains(calls, "tidy "+m) {
			out = append(out, fmt.Sprintf("the Tidy step does not run go mod tidy in %s", m))
		}
	}

	return out
}

// checkModuleJob wants a job that builds, vets, lints and tests contrib/<m>
// in steps that run on every PR.
func checkModuleJob(wf ciWorkflow, m string) []string {
	dir := "contrib/" + m

	var build, lint, test, whole bool

	var out, partial []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		j := wf.Jobs[id]

		for _, st := range j.Steps {
			if st.WorkingDirectory != dir || !runsOnEveryPR(j, st) {
				continue
			}

			switch {
			case strings.Contains(st.Run, "go build ./...") && strings.Contains(st.Run, "go vet ./..."):
				build = true
			case lintRun.MatchString(st.Run):
				lint = true

				if !fullHistory(j) {
					out = append(out, fmt.Sprintf("%s: job %q lints %s with --new-from-rev but does not check out with fetch-depth: 0", id, j.Name, dir))
				}
			case strings.Contains(st.Run, "go test -count=1"):
				test = true

				if p := checkModuleTest(j, st, m); len(p) > 0 {
					partial = append(partial, p...)
				} else {
					whole = true
				}
			}
		}
	}

	// Another job may run some of the module's tests too (the engine rows of
	// contrib/server in the Real-user job), as long as one runs them all.
	if !whole {
		out = append(out, partial...)
	}

	if !build || !lint || !test {
		out = append(out, fmt.Sprintf("%s: CI must build and vet (%v), lint (%v) and test (%v) it", dir, build, lint, test))
	}

	return out
}

// checkModuleTest wants a module's tests run whole through runcheck.
func checkModuleTest(j ciJob, st ciStep, m string) []string {
	if !slices.Contains(runcheckModules(), m) {
		return nil
	}

	js, out := parseJSONStep(j.Name, st)
	if js.kind != "contrib-"+m || js.leg != "all" || filtersTests(js.goTest) || !strings.Contains(js.goTest, " ./... ") {
		out = append(out, fmt.Sprintf("%q step %q must run go test -json ./... (no -run, -skip or -short) and runcheck "+
			"-rows \"contrib-%s/all\"", j.Name, st.Name, m))
	}

	return out
}

var legCondition = regexp.MustCompile(`^matrix\.leg == '[a-z0-9-]+'( \|\| matrix\.leg == '[a-z0-9-]+')*$`)

// runsOnEveryPR reports whether a step runs on every run of its job: it has
// no condition, also runs after a red step (!cancelled()), or only picks legs
// of the job's matrix (after a red step too or not).
func runsOnEveryPR(j ciJob, st ciStep) bool {
	if st.If == "" || st.If == gateIf {
		return true
	}

	cond := strings.TrimSpace(st.If)
	if inner, ok := strings.CutPrefix(cond, "${{ !cancelled() && ("); ok {
		cond, _ = strings.CutSuffix(inner, ") }}")
	}

	if !legCondition.MatchString(cond) {
		return false
	}

	all := matrixValues(j.Strategy.Matrix["leg"])

	for _, m := range stepLegs.FindAllStringSubmatch(st.If, -1) {
		if !slices.Contains(all, m[1]) {
			return false
		}
	}

	return true
}

func fullHistory(j ciJob) bool {
	return slices.ContainsFunc(j.Steps, func(st ciStep) bool {
		return strings.HasPrefix(st.Uses, "actions/checkout") && fmt.Sprint(st.With["fetch-depth"]) == "0"
	})
}

// TestEveryModuleCheckedCatches proves the module guard on the real
// workflow and on breaks of it.
func TestEveryModuleCheckedCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)
	modules := []string{"dockerengine", "realengine", "server", "terraform", "testcontainers"}

	if p := checkModules(t, readCI(t, path), modules); len(p) > 0 {
		t.Fatalf("the real workflow fails: %v", p)
	}

	for name, tc := range map[string]struct {
		mutate func(wf *ciWorkflow)
		want   string
	}{
		"tidy-root-only": {func(wf *ciWorkflow) {
			editJob(wf, tidyJobName, func(j *ciJob) {
				editRunSteps(j, "go mod tidy", func(st *ciStep) { st.Run = strings.Replace(st.Run, " contrib/*/go.mod", "", 1) })
			})
		}, "passes when go mod tidy changes contrib/dockerengine/go.sum"},
		"tidy-ignores-contrib-sum": {func(wf *ciWorkflow) {
			editJob(wf, tidyJobName, func(j *ciJob) {
				editRunSteps(j, "go mod tidy", func(st *ciStep) { st.Run = strings.Replace(st.Run, " 'contrib/*/go.sum'", "", 1) })
			})
		}, "passes when go mod tidy changes contrib/server/go.sum"},
		"realengine-not-linted": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (realengine)", func(j *ciJob) {
				j.Steps = slices.DeleteFunc(j.Steps, func(st ciStep) bool { return lintRun.MatchString(st.Run) })
			})
		}, "contrib/realengine: CI must build and vet (true), lint (false)"},
		"testcontainers-shallow": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (testcontainers)", func(j *ciJob) {
				for i := range j.Steps {
					if strings.HasPrefix(j.Steps[i].Uses, "actions/checkout") {
						j.Steps[i].With = nil
					}
				}
			})
		}, "does not check out with fetch-depth: 0"},
		"dockerengine-tests-dropped": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (dockerengine)", func(j *ciJob) {
				j.Steps = slices.DeleteFunc(j.Steps, func(st ciStep) bool { return strings.Contains(st.Run, "go test") })
			})
		}, "test (false)"},
		"lint-step-off": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (testcontainers)", func(j *ciJob) {
				for i := range j.Steps {
					if lintRun.MatchString(j.Steps[i].Run) {
						j.Steps[i].If = "false"
					}
				}
			})
		}, "contrib/testcontainers: CI must build and vet (true), lint (false)"},
		"terraform-lint-no-leg": {func(wf *ciWorkflow) {
			editJob(wf, terraformLegName, func(j *ciJob) {
				for i := range j.Steps {
					if lintRun.MatchString(j.Steps[i].Run) {
						j.Steps[i].If = "matrix.leg == 'mars'"
					}
				}
			})
		}, "contrib/terraform: CI must build and vet"},
		"realengine-filtered": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (realengine)", func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = strings.Replace(st.Run, "-json", "-json -run TestRDS", 1) })
			})
		}, "no -run, -skip or -short"},
		"testcontainers-filtered": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (testcontainers)", func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, "-json", "-json -run TestWithEnforceAuthAppendsCmd", 1)
				})
			})
		}, "\"contrib-testcontainers/all\""},
		"server-without-runcheck": {func(wf *ciWorkflow) {
			editJob(wf, "Contrib (server)", func(j *ciJob) {
				editRunSteps(j, "go test", func(st *ciStep) { st.Run = "go test -count=1 ./...\n" })
			})
		}, "\"contrib-server/all\""},
	} {
		t.Run(name, func(t *testing.T) {
			wf := readCI(t, path)
			tc.mutate(&wf)

			if p := checkModules(t, wf, modules); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
