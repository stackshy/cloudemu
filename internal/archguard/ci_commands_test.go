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
	compatJobName  = "Compat matrix"
	compileJobName = "Contrib compile"
	formatJobName  = "Format"

	// saveCondition is on every step that saves a cache: a cache of another
	// branch cannot be read by a pull request and takes the quota of the ones
	// that can.
	saveCondition = "github.ref == 'refs/heads/development'"
	// goCacheIf is when the Go cache job runs: on development, unless the caches are new.
	goCacheIf = "${{ !cancelled() && " + saveCondition + " && needs.changes.outputs.caches != 'false' }}"

	smokeEngines = "contrib/server/smoke-engines.sh cloudemu-engines:ci"
)

// exactCommands are the steps each small job of ci.yml must have, by job name
// and word for word. Lint, Test, Race, Format, the compat drift check and the
// other steps of Checks have checks of their own.
func exactCommands() map[string][]string {
	return map[string][]string{
		buildJobName:  {"go build ./...", `go build -o "$RUNNER_TEMP/cloudemu" ./cmd/cloudemu`},
		checksJobName: {"go test -count=1 -run TestGuardStructure ./internal/archguard"},
		compatJobName: {"go run ./internal/compatgen"},
	}
}

// testFilters are the -run and -skip patterns the go test commands of ci.yml
// may have, by job name. A command of any other job runs every test of its
// packages.
func testFilters() map[string][]string {
	return map[string][]string{
		raceJobName: {
			"TestConcurrent", "^TestServeLoad$", "^TestTerraformLifecycle$", "TestEngineIntercepted", "TestUnlockEffects",
			"TestCreateDeleteDataCatalogRaceLeavesNoTags|TestCatalogSeamReentrantConcurrent",
			"TestFailedSaveIsLoud|TestRebuildStopsBackgroundWork|" +
				"TestEnginesKeptOnResetAndRestore|TestInjectRace|TestBackendRebuildWhileInUse",
		},
		testLegName:      {"$SKIP"}, // checkSkip and the shard guard say what SKIP is
		terraformLegName: {"$SKIP"},
		realUserLegName: {
			"$SKIP", "TestRDSEmbeddedPostgresRoundTrip", "^(TestKubectl.*|TestOpenShift_OcLoginE2E)$",
		},
		realUserImageName:                       {`TestTerraformLifecycle/^(${fixture})\$/serve/`},
		"Real-user nightly (${{ matrix.leg }})": {"^TestServeLoad$"},
		checksJobName:                           {"TestGuardStructure", strings.Trim(shellWords(ratchetRun())[4], "'")},
	}
}

// TestGuardCIRunsExactCommands keeps the jobs of ci.yml at their whole check:
// the steps of exactCommands run word for word on every run of their job, the
// Format step fails on any file gofmt lists from the root, the compat matrix
// job fails when compatgen fails, changes a file or adds one, no go test
// command filters its tests but those of testFilters, a pull request is
// checked again when its base branch changes, and the engines image runs real
// Postgres in the other Real-user leg.
func TestGuardCIRunsExactCommands(t *testing.T) {
	t.Parallel()

	wf := readCI(t, filepath.Join(repo(t).root, ciFile))

	for _, p := range checkCommands(t, wf) {
		t.Error(p)
	}
}

func checkCommands(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	out := slices.Concat(checkPullRequestTypes(wf), checkTestFilters(wf), checkFormat(t, wf), checkCompat(t, wf))

	for _, job := range slices.Sorted(maps.Keys(exactCommands())) {
		for _, cmd := range exactCommands()[job] {
			j := wf.Jobs[jobByName(wf, job)]
			if !hasPlainStep(j, cmd, "") && !hasPlainStep(j, cmd, gateIf) {
				out = append(out, fmt.Sprintf("the %s job must have a step that runs exactly %q in the root of the repository, "+
					"without a condition but "+gateIf, job, cmd))
			}
		}
	}

	if !hasPlainStep(wf.Jobs[jobByName(wf, realUserImageName)], smokeEngines, "matrix.leg == 'other'") {
		out = append(out, fmt.Sprintf("the other leg of %s must run %s on every run", realUserImageName, smokeEngines))
	}

	return out
}

// hasPlainStep reports whether j has a step that runs exactly cmd under the
// condition cond, from the root of the repository with the default shell.
func hasPlainStep(j ciJob, cmd, cond string) bool {
	return slices.ContainsFunc(j.Steps, func(st ciStep) bool {
		return strings.TrimSpace(st.Run) == cmd && st.If == cond && st.WorkingDirectory == "" && st.Shell == "" && !truthy(st.ContinueOnError)
	})
}

// checkPullRequestTypes wants a run for each push to a pull request, and none for
// a new title or description, which would run every job again on the same files.
func checkPullRequestTypes(wf ciWorkflow) []string {
	pr, _ := wf.On["pull_request"].(map[string]any)
	types := matrixValues(pr["types"])

	var out []string

	for _, want := range []string{"opened", "synchronize", "reopened"} {
		if !slices.Contains(types, want) {
			out = append(out, fmt.Sprintf("on.pull_request.types must list %s, got %v", want, types))
		}
	}

	if slices.Contains(types, "edited") {
		out = append(out, "on.pull_request.types must not list edited: a new description would run every job again")
	}

	return out
}

// checkTestFilters reports every go test command with a -run or -skip pattern
// testFilters does not list for its job, and every -short.
func checkTestFilters(wf ciWorkflow) []string {
	var out []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		j := wf.Jobs[id]

		for _, st := range j.Steps {
			for _, r := range testRuns(st) {
				for _, p := range []string{r.run, r.skip} {
					if p != "" && !slices.Contains(testFilters()[j.Name], p) {
						out = append(out, fmt.Sprintf("%s: step %q filters its tests with %q, which testFilters does not list", id, st.Name, p))
					}
				}
			}

			for _, line := range strings.Split(st.Run, "\n") {
				if !strings.HasPrefix(strings.TrimSpace(line), "#") && goTestCmd.MatchString(line) && slices.Contains(strings.Fields(line), "-short") {
					out = append(out, fmt.Sprintf("%s: step %q runs go test -short", id, st.Name))
				}
			}
		}
	}

	return out
}

// checkFormat runs the Format step with a fake gofmt.
func checkFormat(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	_, st := runStepOf(t, wf, formatJobName, "gofmt")

	var out []string

	if st.If != "" || st.WorkingDirectory != "" {
		out = append(out, fmt.Sprintf("the %s step must run in the root of the repository without a condition", formatJobName))
	}

	for _, listed := range []string{"", "server/x.go"} {
		r := stepRun{script: st.Run, dir: t.TempDir(), tools: map[string]string{"gofmt": "echo " + shellQuote(listed)}}.run(t)

		if !slices.Contains(r.calls, "gofmt -l .") {
			out = append(out, fmt.Sprintf("the %s step must run gofmt -l ., it runs %v", formatJobName, r.calls))
		}

		if (r.code == 0) != (listed == "") {
			out = append(out, fmt.Sprintf("the %s step exits %d when gofmt lists %q", formatJobName, r.code, listed))
		}
	}

	return out
}

// checkCompat runs the steps of the compat matrix job with a fake compatgen
// that passes, fails, changes a file or writes a new one.
func checkCompat(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	fakeGo := `case "$*" in "run ./internal/compatgen")
  case "$GEN" in
    red) exit 1 ;;
    modify) echo changed >> docs/compat/aws.md ;;
    add) echo new > docs/compat/gcp.md ;;
  esac ;;
esac`

	var out []string

	for _, mode := range []string{"none", "red", "modify", "add"} {
		dir, _ := gitRepo(t, map[string]string{"docs/compat/aws.md": "aws\n"})
		failed := false

		for _, st := range wf.Jobs[jobByName(wf, compatJobName)].Steps {
			if st.Run == "" || failed {
				continue
			}

			r := stepRun{script: st.Run, dir: dir, env: map[string]string{"GEN": mode}, tools: map[string]string{"go": fakeGo}}.run(t)
			failed = r.code != 0
		}

		if failed != (mode != "none") {
			out = append(out, fmt.Sprintf("the %s job must fail exactly when compatgen fails or changes docs/compat, with %q it failed: %v",
				compatJobName, mode, failed))
		}
	}

	return out
}

// TestCIRunsExactCommandsCatches proves the guard on the breaks the rule check
// of the CI found.
func TestCIRunsExactCommandsCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	if p := checkCommands(t, readCI(t, path)); len(p) > 0 {
		t.Fatalf("the real workflow fails: %v", p)
	}

	replace := func(job, from, to string) func(wf *ciWorkflow) {
		return func(wf *ciWorkflow) {
			editJob(wf, job, func(j *ciJob) {
				editRunSteps(j, from, func(st *ciStep) { st.Run = strings.Replace(st.Run, from, to, 1) })
			})
		}
	}

	for name, tc := range map[string]struct {
		mutate func(wf *ciWorkflow)
		want   string
	}{
		"build-one-command":  {replace(buildJobName, "go build ./...", "go build ./cmd/..."), "the Build job"},
		"structure-other":    {replace(checksJobName, "TestGuardStructure", "TestStructure"), "the Checks job"},
		"format-one-tree":    {replace(formatJobName, "gofmt -l .", "gofmt -l server"), "must run gofmt -l ."},
		"format-report-only": {replace(formatJobName, `test -z "$unformatted"`, "true"), "exits 0 when gofmt lists"},
		"compat-stat":        {replace(compatJobName, "exit 1", "true"), `with "modify" it failed: false`},
		"compat-tracked": {replace(compatJobName, "git status --porcelain -- docs/compat/", "git diff --name-only docs/compat/"),
			`with "add" it failed: false`},
		"test-short":       {replace(testLegName, "go test -count=1", "go test -count=1 -short"), "go test -short"},
		"test-skip":        {replace(testLegName, `-skip "$SKIP"`, "-skip 'TestFlaky|TestSlow'"), "filters its tests with"},
		"structure-filter": {replace(checksJobName, "-run TestGuardStructure", "-run TestStructure"), "filters its tests with"},
		"push-unrun":       {func(wf *ciWorkflow) { wf.On["pull_request"] = nil }, "must list synchronize"},
		"edit-runs-again": {func(wf *ciWorkflow) {
			wf.On["pull_request"] = map[string]any{"types": []any{"opened", "synchronize", "reopened", "edited"}}
		}, "must not list edited"},
		"engines-off": {func(wf *ciWorkflow) {
			editJob(wf, realUserImageName, func(j *ciJob) { editRunSteps(j, smokeEngines, func(st *ciStep) { st.If = "false" }) })
		}, "must run " + smokeEngines},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wf := readCI(t, path)
			tc.mutate(&wf)

			if p := checkCommands(t, wf); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}

// requiredChecks are the check names the ruleset requires (owner decision 22)
// and the file whose job reports each.
func requiredChecks() map[string]string {
	return map[string]string{
		"Test": "ci.yml", realUserGateName: "ci.yml", terraformGateName: "ci.yml", "Lint": "ci.yml", formatJobName: "ci.yml",
		"CodeQL (SAST)": "security.yml",
	}
}

// TestGuardRequiredCheckNames keeps each required check the result of one job:
// GitHub calls a required check that two jobs report ambiguous, and a job that
// only prints ok would pass for the real one.
func TestGuardRequiredCheckNames(t *testing.T) {
	t.Parallel()

	for _, p := range checkNames(allWorkflows(t)) {
		t.Error(p)
	}
}

// allWorkflows reads every workflow, by file name.
func allWorkflows(t *testing.T) map[string]ciWorkflow {
	t.Helper()

	dir := filepath.Join(repo(t).root, ".github", "workflows")
	out := map[string]ciWorkflow{}

	for _, ext := range []string{"*.yml", "*.yaml"} {
		files, err := filepath.Glob(filepath.Join(dir, ext))
		if err != nil {
			t.Fatal(err)
		}

		for _, f := range files {
			out[filepath.Base(f)] = readCI(t, f)
		}
	}

	return out
}

func checkNames(files map[string]ciWorkflow) []string {
	at := map[string][]string{}

	for _, file := range slices.Sorted(maps.Keys(files)) {
		for _, id := range slices.Sorted(maps.Keys(files[file].Jobs)) {
			name := files[file].Jobs[id].Name
			if name == "" {
				name = id // GitHub reports a job without a name by its id
			}

			at[name] = append(at[name], file)
		}
	}

	var out []string

	for _, name := range slices.Sorted(maps.Keys(requiredChecks())) {
		if want := []string{requiredChecks()[name]}; !slices.Equal(at[name], want) {
			out = append(out, fmt.Sprintf("the check %q must be one job of %s, jobs with that name are in %v", name, want[0], at[name]))
		}
	}

	return out
}

func TestRequiredCheckNamesCatches(t *testing.T) {
	t.Parallel()

	labels := func(id, name string) ciWorkflow { return ciWorkflow{Jobs: map[string]ciJob{id: {Name: name}}} }

	for name, tc := range map[string]struct {
		extra ciWorkflow
		want  string
	}{
		"same-name": {labels("ok", "Lint"), `"Lint" must be one job`},
		"same-id":   {labels("Test", ""), `"Test" must be one job`},
	} {
		t.Run(name, func(t *testing.T) {
			files := allWorkflows(t)
			files["labels.yml"] = tc.extra

			if p := checkNames(files); len(p) != 1 || !strings.Contains(p[0], tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}

// TestGuardOnlyDevelopmentSavesCaches keeps the Actions cache quota for caches
// pull requests can read, the ones of the base branch: in every workflow a
// step saves a cache only on development, and actions/cache, setup-go's own
// cache and a docker cache-to, which save on every branch, run on no other. Only
// the Go cache job saves the Go build and module caches: with one per job they
// push each other out of the quota and every job compiles from nothing.
func TestGuardOnlyDevelopmentSavesCaches(t *testing.T) {
	t.Parallel()

	files := allWorkflows(t)

	for _, file := range slices.Sorted(maps.Keys(files)) {
		for _, p := range checkCacheSaves(files[file]) {
			t.Errorf("%s: %s", file, p)
		}
	}
}

func checkCacheSaves(wf ciWorkflow) []string {
	var out []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		for _, st := range wf.Jobs[id].Steps {
			action, _, _ := strings.Cut(st.Uses, "@")
			to, _ := st.With["cache-to"].(string)

			switch {
			case action == "actions/cache" && st.If != "${{ "+saveCondition+" }}":
				out = append(out, fmt.Sprintf("%s: step %q uses actions/cache, which saves on every branch: use actions/cache/restore", id, st.Name))
			case action == "actions/cache/save" && !strings.Contains(st.If, saveCondition):
				out = append(out, fmt.Sprintf("%s: step %q saves a cache without the condition %s", id, st.Name, saveCondition))
			case action == "actions/cache/save" && wf.Jobs[id].Name != goCacheJobName && savesGoCache(st):
				out = append(out, fmt.Sprintf("%s: step %q saves a Go cache; only the %s job does", id, st.Name, goCacheJobName))
			case action == "actions/setup-go" && fmt.Sprint(st.With["cache"]) != "false":
				out = append(out, fmt.Sprintf("%s: setup-go must have cache: false, its cache saves on every branch", id))
			case to != "" && !strings.HasPrefix(to, "${{ "+saveCondition+" && "):
				out = append(out, fmt.Sprintf("%s: step %q has a cache-to without the condition %s", id, st.Name, saveCondition))
			}
		}
	}

	return out
}

// TestGuardCachesReplaced keeps one generation of the caches with a key per
// commit: more of them fill the quota. Only the job that fills them, which runs
// on development alone, may write to the caches of the repository. And the cache
// of the image has to be saved after cache-dance took it out of buildkit.
func TestGuardCachesReplaced(t *testing.T) {
	t.Parallel()

	for _, p := range checkCachesReplaced(t, readCI(t, filepath.Join(repo(t).root, ciFile))) {
		t.Error(p)
	}

	for file, wf := range allWorkflows(t) {
		for _, p := range checkCacheWriters(wf) {
			t.Errorf("%s: %s", file, p)
		}
	}
}

// checkCacheWriters wants actions: write in no job but the Go cache one.
func checkCacheWriters(wf ciWorkflow) []string {
	var out []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		j := wf.Jobs[id]
		if own := j.Name == goCacheJobName && j.If == goCacheIf; j.Permissions["actions"] == "write" && !own {
			out = append(out, fmt.Sprintf("%s: only %q, on development, may have actions: write", id, goCacheJobName))
		}
	}

	return out
}

func checkCachesReplaced(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	j, st := runStepOf(t, wf, goCacheJobName, "DELETE")

	var out []string

	if n := len(j.Steps); j.Steps[n-1].Name != st.Name || st.If != "" {
		out = append(out, "the caches are deleted after the new ones are saved: as the last step")
	}

	var replaced []string

	include, _ := j.Strategy.Matrix["include"].([]any)
	for _, leg := range include {
		row, _ := leg.(map[string]any)
		replaced = append(replaced, strings.Fields(fmt.Sprint(row["replaces"]))...)
	}

	for _, name := range []string{"gobuild", "gorace", "lint", "image-go"} {
		if !slices.Contains(replaced, name) {
			out = append(out, fmt.Sprintf("no leg replaces the %s caches", name))
		}
	}

	// gh applies the filter: this one hands out what it leaves.
	run := stepRun{script: st.Run, dir: t.TempDir(), env: map[string]string{"REPLACES": "gobuild lint", "RUNNER_OS": "Linux", "GITHUB_REPOSITORY": "o/r"},
		tools: map[string]string{"gh": `case "$*" in *DELETE*/12) exit 1 ;; *key=gobuild-*) printf '11\n12\n' ;; *key=lint-*) exit 1 ;; esac`}}
	r := run.run(t)

	list := func(name string) string {
		return "gh api repos/o/r/actions/caches?ref=refs/heads/development&key=" + name +
			"-Linux-&sort=created_at&direction=desc&per_page=100 --jq .actions_caches[1:][].id"
	}
	want := []string{list("gobuild"), "gh api -X DELETE repos/o/r/actions/caches/11", "gh api -X DELETE repos/o/r/actions/caches/12", list("lint")}

	if r.code != 0 || !slices.Equal(r.calls, want) {
		out = append(out, fmt.Sprintf("the step must delete all but the newest cache of development and never fail: exit %d, calls %q, want %q",
			r.code, r.calls, want))
	}

	return append(out, checkImageCache(wf)...)
}

// checkImageCache wants actions/cache before cache-dance: the ends of steps run
// in the opposite order, so it saves what cache-dance took out.
func checkImageCache(wf ciWorkflow) []string {
	step := func(uses string) int {
		return slices.IndexFunc(wf.Jobs[jobByName(wf, imageJobName)].Steps, func(st ciStep) bool { return strings.HasPrefix(st.Uses, uses) })
	}

	if save, dance := step("actions/cache@"), step("reproducible-containers/buildkit-cache-dance@"); save < 0 || dance < save {
		return []string{"the Docker image job must save its Go cache with actions/cache in a step before cache-dance"}
	}

	return nil
}

// TestImageCacheStartsAgain: the Go cache of the image grows with every run, and
// filled the disk of a nightly run. The step empties it only when it is too big.
func TestImageCacheStartsAgain(t *testing.T) {
	t.Parallel()

	wf := allWorkflows(t)["ci.yml"]
	steps := wf.Jobs[jobByName(wf, imageJobName)].Steps
	at := slices.IndexFunc(steps, func(st ciStep) bool { return strings.Contains(st.Run, "du -sm go-build-cache") })
	dance := slices.IndexFunc(steps, func(st ciStep) bool { return strings.Contains(st.Uses, "buildkit-cache-dance@") })

	if at < 1 || at > dance || !strings.HasPrefix(steps[at-1].Uses, "actions/cache") {
		t.Fatalf("the size check is step %d, want it between the cache and cache-dance (%d)", at, dance)
	}

	for size, kept := range map[string]bool{"3500": true, "7000": true, "7001": false} {
		dir := t.TempDir()
		entry := filepath.Join(dir, "go-build-cache", "entry")

		if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(entry, nil, 0o600); err != nil {
			t.Fatal(err)
		}

		r := stepRun{script: steps[at].Run, dir: dir, tools: map[string]string{"du": "printf '" + size + "\\tgo-build-cache\\n'", "sudo": `"$@"`}}.run(t)

		_, err := os.Stat(entry)
		if r.code != 0 || (err == nil) != kept {
			t.Errorf("%s MB: exit %d, cache kept %v, want %v: %s", size, r.code, err == nil, kept, r.output)
		}

		if _, err := os.Stat(filepath.Dir(entry)); err != nil {
			t.Errorf("%s MB: cache-dance needs the folder: %v", size, err)
		}
	}
}

func TestCachesReplacedCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	edit := func(from, to string) func(j *ciJob) {
		return func(j *ciJob) {
			editRunSteps(j, "DELETE", func(st *ciStep) { st.Run = strings.Replace(st.Run, from, to, 1) })
		}
	}

	for name, tc := range map[string]struct {
		job    string
		mutate func(j *ciJob)
		want   string
	}{
		"deletes-the-newest": {goCacheJobName, edit("[1:]", "[0:]"), "all but the newest"},
		"oldest-first":       {goCacheJobName, edit("direction=desc", "direction=asc"), "all but the newest"},
		"any-branch":         {goCacheJobName, edit("ref=refs/heads/development&", ""), "all but the newest"},
		"fails-the-job":      {goCacheJobName, edit(`if gh api -X DELETE "$caches/$id" > /dev/null; then`, `gh api -X DELETE "$caches/$id"; if true; then`), "never fail"},
		"before-the-save": {goCacheJobName, func(j *ciJob) {
			n := len(j.Steps)
			j.Steps[n-1], j.Steps[n-2] = j.Steps[n-2], j.Steps[n-1]
		}, "as the last step"},
		"keeps-lint": {goCacheJobName, func(j *ciJob) {
			for _, leg := range j.Strategy.Matrix["include"].([]any) {
				leg.(map[string]any)["replaces"] = "gobuild gorace image-go"
			}
		}, "replaces the lint caches"},
		"image-saved-early": {imageJobName, func(j *ciJob) { slices.Reverse(j.Steps) }, "before cache-dance"},
		"other-writer":      {lintJobName, func(j *ciJob) { j.Permissions = map[string]string{"actions": "write"} }, "may have actions: write"},
		"on-pull-requests":  {goCacheJobName, func(j *ciJob) { j.If = "" }, "may have actions: write"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wf := readCI(t, path)
			editJob(&wf, tc.job, tc.mutate)

			if p := append(checkCachesReplaced(t, wf), checkCacheWriters(wf)...); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}

// savesGoCache reports whether a step saves the Go build or module cache.
func savesGoCache(st ciStep) bool {
	p, _ := st.With["path"].(string)

	return strings.Contains(p, "~/.cache/go-build") || strings.Contains(p, "~/go/pkg/mod")
}

func TestOnlyDevelopmentSavesCachesCatches(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		step ciStep
		want string
	}{
		"cache-action": {ciStep{Uses: "actions/cache@v4"}, "uses actions/cache"},
		"save-always":  {ciStep{Uses: "actions/cache/save@v4", If: "always()"}, "saves a cache without"},
		"go-build-per-job": {ciStep{Uses: "actions/cache/save@v4", If: saveCondition, With: map[string]any{"path": "~/.cache/go-build"}},
			"saves a Go cache"},
		"setup-go":       {ciStep{Uses: "actions/setup-go@v5"}, "cache: false"},
		"setup-go-cache": {ciStep{Uses: "actions/setup-go@v5", With: map[string]any{"cache": true}}, "cache: false"},
		"docker":         {ciStep{Uses: "docker/build-push-action@v6", With: map[string]any{"cache-to": "type=gha"}}, "has a cache-to"},
	} {
		t.Run(name, func(t *testing.T) {
			p := checkCacheSaves(ciWorkflow{Jobs: map[string]ciJob{"j": {Steps: []ciStep{tc.step}}}})
			if len(p) != 1 || !strings.Contains(p[0], tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
