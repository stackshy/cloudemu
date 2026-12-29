package archguard

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	releaseJobName = "Release builds (${{ matrix.target }})"
	cliPackage     = "./cmd/cloudemu"
	goreleaserFile = ".goreleaser.yaml"
	ciPassedScript = ".github/scripts/ci-passed.sh"
	ciPassedRun    = ciPassedScript + ` "$GITHUB_REPOSITORY" "$(git rev-parse HEAD)"`
)

// releaseWorkflows are the workflows a version tag starts, each with the jobs
// that publish nothing and need no result of CI.
func releaseWorkflows() map[string][]string {
	return map[string][]string{"docker.yml": {"newest"}, "release.yml": nil}
}

// goreleaserConfig is the part of .goreleaser.yaml the guard reads.
type goreleaserConfig struct {
	Builds []struct {
		Main   string   `yaml:"main"`
		Env    []string `yaml:"env"`
		Goos   []string `yaml:"goos"`
		Goarch []string `yaml:"goarch"`
	} `yaml:"builds"`
}

// TestGuardReleaseShipsWhatCITested keeps a release to what a pull request
// built and tested: the Release builds job has a leg for every platform of
// .goreleaser.yaml and of the published images, on every run but a pull request
// to development. Run with a fake go, each builds the CLI without cgo and fails
// when that does not build. On a pull request to development one leg type-checks
// the CLI for the same platforms with internal/platformcheck, and the merge
// queue and the push after the merge build them. The images docker.yml pushes come
// from the context and the Dockerfile of the two images ci.yml tests; and
// every publishing job of docker.yml and release.yml waits for the job that
// wants the required checks green on the tagged commit, and checks out the same
// commit as that job. GoReleaser builds one platform at a time, because four at
// once need more memory than the machine has.
func TestGuardReleaseShipsWhatCITested(t *testing.T) {
	t.Parallel()

	for _, p := range checkRelease(t, allWorkflows(t), readGoreleaser(t)) {
		t.Error(p)
	}
}

func readGoreleaser(t *testing.T) goreleaserConfig {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(repo(t).root, goreleaserFile))
	if err != nil {
		t.Fatal(err)
	}

	var cfg goreleaserConfig
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}

	return cfg
}

func checkRelease(t *testing.T, files map[string]ciWorkflow, cfg goreleaserConfig) []string {
	t.Helper()

	out := slices.Concat(checkReleaseBuilds(t, files, cfg), checkPublishedImages(files))

	for _, file := range slices.Sorted(maps.Keys(releaseWorkflows())) {
		out = append(out, checkWaitsForCI(file, files[file], releaseWorkflows()[file])...)
	}

	return out
}

// checkReleaseBuilds compares the platforms the Release builds step builds
// with the ones a release ships.
func checkReleaseBuilds(t *testing.T, files map[string]ciWorkflow, cfg goreleaserConfig) []string {
	t.Helper()

	var (
		out  []string
		want []string
	)

	for _, b := range cfg.Builds {
		if b.Main != cliPackage || !slices.Contains(b.Env, "CGO_ENABLED=0") {
			out = append(out, fmt.Sprintf("%s: the build of %s must be %s with CGO_ENABLED=0", goreleaserFile, b.Main, cliPackage))
		}

		for _, goos := range b.Goos {
			for _, arch := range b.Goarch {
				want = append(want, goos+"/"+arch)
			}
		}
	}

	for _, st := range pushSteps(files["docker.yml"]) {
		platforms, _ := st.With["platforms"].(string)
		want = append(want, strings.Split(platforms, ",")...)
	}

	slices.Sort(want)
	want = slices.Compact(want)

	j, st := runStepOf(t, files["ci.yml"], releaseJobName, "go build")
	if st.Env["TARGET"] != "${{ matrix.target }}" {
		out = append(out, fmt.Sprintf("the %s step must read TARGET from the matrix, got %v", releaseJobName, st.Env))
	}

	m := releaseMatrix.FindStringSubmatch(fmt.Sprint(j.Strategy.Matrix["target"]))
	if m == nil {
		return append(out, fmt.Sprintf("the matrix of %s must have one leg for a pull request to development and one per platform for any other run, "+
			"got %v", releaseJobName, j.Strategy.Matrix["target"]))
	}

	targets := strings.Split(m[1], `", "`)
	slices.Sort(targets)

	if !slices.Equal(targets, want) {
		out = append(out, fmt.Sprintf("the legs of %s are %v, a release ships %v", releaseJobName, targets, want))
	}

	out = append(out, checkPlatformCheck(t, st, want)...)

	return append(out, checkFullBuilds(t, st, want)...)
}

// releaseMatrix is the matrix of the Release builds job: a pull request to
// development type-checks every platform in one leg, any other run builds each
// in its own.
var releaseMatrix = regexp.MustCompile(`^\$\{\{ fromJSON\(github\.event_name == 'pull_request' && github\.base_ref != 'master' && ` +
	`'\["` + everyPlatform + `"\]' \|\| '\["([a-z0-9/", ]+)"\]'\) \}\}$`)

// everyPlatform is the leg that type-checks the CLI for all of them.
const everyPlatform = "every platform"

// checkPlatformCheck wants the leg of a pull request to type-check the CLI for
// every platform, and to fail when that fails.
func checkPlatformCheck(t *testing.T, st ciStep, want []string) []string {
	t.Helper()

	var out []string

	env := map[string]string{"TARGET": everyPlatform}
	r := stepRun{script: st.Run, dir: t.TempDir(), env: env, tools: map[string]string{"go": "exit 0"}}.run(t)

	for _, p := range want {
		if !slices.ContainsFunc(r.calls, func(c string) bool {
			return strings.HasPrefix(c, "go run ./internal/platformcheck "+cliPackage+" ") && slices.Contains(strings.Fields(c), p)
		}) {
			out = append(out, fmt.Sprintf("the %s job does not check %s for %s on a pull request", releaseJobName, cliPackage, p))
		}
	}

	if broken := (stepRun{script: st.Run, dir: t.TempDir(), env: env, tools: map[string]string{"go": "exit 1"}}).run(t); broken.code == 0 {
		out = append(out, fmt.Sprintf("the %s job passes on a pull request when the platform check fails", releaseJobName))
	}

	return out
}

// checkFullBuilds wants the leg of each platform to compile the CLI for it, and
// to fail when that fails.
func checkFullBuilds(t *testing.T, st ciStep, want []string) []string {
	t.Helper()

	var out []string

	for _, p := range want {
		env := map[string]string{"TARGET": p}

		r := stepRun{script: st.Run, dir: t.TempDir(), env: env, tools: map[string]string{"go": `echo "built $GOOS/$GOARCH cgo=$CGO_ENABLED $*"`}}.run(t)
		if r.code != 0 || !strings.Contains(r.output, "built "+p+" cgo=0 build -o /dev/null "+cliPackage+"\n") {
			out = append(out, fmt.Sprintf("the %s job does not build %s for %s, which a release ships", releaseJobName, cliPackage, p))
		}

		if broken := (stepRun{script: st.Run, dir: t.TempDir(), env: env, tools: map[string]string{"go": "exit 1"}}).run(t); broken.code == 0 {
			out = append(out, fmt.Sprintf("the %s job passes when the build for %s fails", releaseJobName, p))
		}
	}

	return out
}

// pushSteps returns the steps that push an image.
func pushSteps(wf ciWorkflow) []ciStep {
	var out []ciStep

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		for _, st := range wf.Jobs[id].Steps {
			if strings.HasPrefix(st.Uses, "docker/build-push-action@") && truthy(st.With["push"]) {
				out = append(out, st)
			}
		}
	}

	return out
}

// checkPublishedImages wants the pushed images to come from the same context
// and Dockerfile as the images ci.yml tests, each once.
func checkPublishedImages(files map[string]ciWorkflow) []string {
	source := func(st ciStep) string {
		file, _ := st.With["file"].(string)
		if file == "" {
			file = "Dockerfile"
		}

		return fmt.Sprintf("context %v, file %s, target %v", st.With["context"], path.Clean(file), st.With["target"])
	}

	var tested, pushed []string

	for _, job := range []string{imageJobName, enginesJobName} {
		for _, st := range files["ci.yml"].Jobs[jobByName(files["ci.yml"], job)].Steps {
			if strings.HasPrefix(st.Uses, "docker/build-push-action@") {
				tested = append(tested, source(st))
			}
		}
	}

	for _, st := range pushSteps(files["docker.yml"]) {
		pushed = append(pushed, source(st))
	}

	slices.Sort(tested)
	slices.Sort(pushed)

	if len(pushed) == 0 || !slices.Equal(tested, pushed) {
		return []string{fmt.Sprintf("docker.yml pushes images from %q, ci.yml tests the ones from %q", pushed, tested)}
	}

	return nil
}

// checkWaitsForCI wants every job of wf but free and the check itself to need,
// directly or through another job, the job that runs ciPassedRun.
func checkWaitsForCI(file string, wf ciWorkflow, free []string) []string {
	gate := ""

	for id, j := range wf.Jobs {
		if j.If == "" && !truthy(j.ContinueOnError) && hasPlainStep(j, ciPassedRun, "") {
			gate = id
		}
	}

	if gate == "" {
		return []string{fmt.Sprintf("%s: no job runs %s without a condition", file, ciPassedRun)}
	}

	var out []string

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		if ref, want := checkoutRefs(wf.Jobs[id]), checkoutRefs(wf.Jobs[gate]); len(ref) > 0 && !slices.Equal(ref, want) {
			out = append(out, fmt.Sprintf("%s: job %s checks out %q, %s tested %q", file, id, ref, gate, want))
		}

		for _, st := range wf.Jobs[id].Steps {
			if args, _ := st.With["args"].(string); strings.HasPrefix(st.Uses, "goreleaser/") && !strings.HasSuffix(args, " --parallelism 1") {
				out = append(out, fmt.Sprintf("%s: %q builds several platforms at once, which needs more memory than the machine has", file, args))
			}
		}
	}

	var waits func(id string) bool

	waits = func(id string) bool {
		return slices.ContainsFunc(wf.Jobs[id].Needs, func(n string) bool { return n == gate || waits(n) })
	}

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		// A condition such as always() would run the job after a red check.
		if id != gate && !slices.Contains(free, id) && (!waits(id) || strings.Contains(wf.Jobs[id].If, "always()") ||
			strings.Contains(wf.Jobs[id].If, "cancelled()") || strings.Contains(wf.Jobs[id].If, "failure()")) {
			out = append(out, fmt.Sprintf("%s: job %s publishes without waiting for %s", file, id, gate))
		}
	}

	return out
}

// checkoutRefs is what the checkouts of j ask for, "" for the commit of the event.
func checkoutRefs(j ciJob) []string {
	var refs []string

	for _, st := range j.Steps {
		if strings.HasPrefix(st.Uses, "actions/checkout@") {
			ref, _ := st.With["ref"].(string)
			refs = append(refs, ref)
		}
	}

	slices.Sort(refs)

	return slices.Compact(refs)
}

// TestCIPassedScript runs the script of the release workflows with a fake gh:
// only a commit with every required check green passes.
func TestCIPassedScript(t *testing.T) {
	t.Parallel()

	script := filepath.Join(repo(t).root, filepath.FromSlash(ciPassedScript))

	const (
		green = "2026-01-01T00:00:00Z\tTest\tcompleted\tsuccess\n" +
			"2026-01-01T00:00:00Z\tReal-user (Docker)\tcompleted\tsuccess\n" +
			"2026-01-01T00:00:00Z\tContrib (terraform)\tcompleted\tsuccess\n"
		later = "2026-01-02T00:00:00Z\t"
	)

	for name, tc := range map[string]struct {
		runs string
		code int
	}{
		"green":          {green, 0},
		"red":            {green + later + "Test\tcompleted\tfailure\n", 1},
		"skipped":        {green + later + "Real-user (Docker)\tcompleted\tskipped\n", 1},
		"cancelled":      {green + later + "Contrib (terraform)\tcompleted\tcancelled\n", 1},
		"red-then-green": {"2025-01-01T00:00:00Z\tTest\tcompleted\tfailure\n" + green, 0},
		"running":        {green + later + "Test\tin_progress\t-\n", 1},
		"no-run":         {"", 1},
		"shard-only":     {strings.ReplaceAll(green, "\tTest\t", "\tTest (1/6)\t"), 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := stepRun{
				script: "bash " + shellQuote(script) + " stackshy/cloudemu abc123", dir: t.TempDir(),
				env:   map[string]string{"CI_WAIT_SECONDS": "0", "CI_POLL_SECONDS": "0"},
				tools: map[string]string{"gh": "printf '%b' " + shellQuote(tc.runs)},
			}.run(t)

			if r.code != tc.code {
				t.Errorf("exit %d, want %d: %s", r.code, tc.code, r.output)
			}

			if !strings.Contains(strings.Join(r.calls, "\n"), "repos/stackshy/cloudemu/commits/abc123/check-runs") {
				t.Errorf("gh calls = %q, want the check runs of the commit", r.calls)
			}
		})
	}
}

// TestReleaseShipsWhatCITestedCatches proves the release guard on breaks of
// the workflows.
func TestReleaseShipsWhatCITestedCatches(t *testing.T) {
	t.Parallel()

	if p := checkRelease(t, allWorkflows(t), readGoreleaser(t)); len(p) > 0 {
		t.Fatalf("the real workflows fail: %v", p)
	}

	for name, tc := range map[string]struct {
		mutate func(files map[string]ciWorkflow, cfg *goreleaserConfig)
		want   string
	}{
		"new-platform": {func(_ map[string]ciWorkflow, cfg *goreleaserConfig) {
			cfg.Builds[0].Goos = append(cfg.Builds[0].Goos, "freebsd")
		}, "a release ships [darwin/amd64 darwin/arm64 freebsd/amd64"},
		"build-failure-ignored": {func(files map[string]ciWorkflow, _ *goreleaserConfig) {
			ci := files["ci.yml"]
			editJob(&ci, releaseJobName, func(j *ciJob) {
				editRunSteps(j, "go build", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, "/dev/null ./cmd/cloudemu", "/dev/null ./cmd/cloudemu || echo red", 1)
				})
			})
		}, "passes when the build for"},
		"platform-check-ignored": {func(files map[string]ciWorkflow, _ *goreleaserConfig) {
			ci := files["ci.yml"]
			editJob(&ci, releaseJobName, func(j *ciJob) {
				editRunSteps(j, "go build", func(st *ciStep) {
					st.Run = strings.Replace(st.Run, "windows/arm64\n", "windows/arm64 || echo red\n", 1)
				})
			})
		}, "when the platform check fails"},
		"master-only-checked": {func(files map[string]ciWorkflow, _ *goreleaserConfig) {
			ci := files["ci.yml"]
			editJob(&ci, releaseJobName, func(j *ciJob) {
				j.Strategy.Matrix["target"] = strings.Replace(fmt.Sprint(j.Strategy.Matrix["target"]), " && github.base_ref != 'master'", "", 1)
			})
		}, "one per platform for any other run"},
		"queue-only-checked": {func(files map[string]ciWorkflow, _ *goreleaserConfig) {
			ci := files["ci.yml"]
			editJob(&ci, releaseJobName, func(j *ciJob) {
				j.Strategy.Matrix["target"] = strings.Replace(fmt.Sprint(j.Strategy.Matrix["target"]), "== 'pull_request'", "!= 'push'", 1)
			})
		}, "one per platform for any other run"},
		"platform-left-out": {func(files map[string]ciWorkflow, _ *goreleaserConfig) {
			ci := files["ci.yml"]
			editJob(&ci, releaseJobName, func(j *ciJob) {
				j.Strategy.Matrix["target"] = strings.Replace(fmt.Sprint(j.Strategy.Matrix["target"]), `"linux/arm64", `, "", 1)
			})
		}, "the legs of " + releaseJobName},
		"other-dockerfile": {func(files map[string]ciWorkflow, _ *goreleaserConfig) {
			pushSteps(files["docker.yml"])[0].With["file"] = "Dockerfile.release"
		}, "Dockerfile.release"},
		"no-ci-check": {func(files map[string]ciWorkflow, _ *goreleaserConfig) {
			delete(files["release.yml"].Jobs, "ci-passed")
		}, "release.yml: no job runs"},
		"publish-without-waiting": {func(files map[string]ciWorkflow, _ *goreleaserConfig) {
			j := files["docker.yml"].Jobs["publish"]
			j.Needs = ciList{"newest"}
			files["docker.yml"].Jobs["publish"] = j
		}, "docker.yml: job publish publishes without waiting"},
		"other-commit-tested": {func(files map[string]ciWorkflow, _ *goreleaserConfig) {
			delete(files["release.yml"].Jobs["ci-passed"].Steps[0].With, "ref")
		}, "release.yml: job goreleaser checks out"},
		"all-platforms-at-once": {func(files map[string]ciWorkflow, _ *goreleaserConfig) {
			for _, st := range files["release.yml"].Jobs["goreleaser"].Steps {
				if strings.HasPrefix(st.Uses, "goreleaser/") {
					st.With["args"] = "release --clean"
				}
			}
		}, "builds several platforms at once"},
	} {
		t.Run(name, func(t *testing.T) {
			files, cfg := allWorkflows(t), readGoreleaser(t)
			tc.mutate(files, &cfg)

			if p := checkRelease(t, files, cfg); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
