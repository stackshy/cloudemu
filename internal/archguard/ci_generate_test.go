package archguard

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const generateJobName = checksJobName

// TestGuardGeneratedFilesFresh keeps docs/coverage and the other generated
// files fresh: the Checks job runs on every change, and its
// go generate step, run with a fake go generate, passes when
// go generate ./... changes nothing and fails when it modifies a committed
// file or writes a new one.
func TestGuardGeneratedFilesFresh(t *testing.T) {
	t.Parallel()

	wf := readCI(t, filepath.Join(repo(t).root, ciFile))

	for _, p := range checkGenerate(t, wf) {
		t.Error(p)
	}
}

func checkGenerate(t *testing.T, wf ciWorkflow) []string {
	t.Helper()

	id := jobByName(wf, generateJobName)
	if id == "" {
		return []string{fmt.Sprintf("no job named %q", generateJobName)}
	}

	var out []string

	j, st := runStepOf(t, wf, generateJobName, "go generate")
	if j.If != "" || st.If != gateIf {
		out = append(out, fmt.Sprintf("the go generate step of %q must run on every change and after a red step, got if: %q and %q",
			generateJobName, j.If, st.If))
	}

	// The fake go generate leaves the tree alone, rewrites a committed file
	// or writes a new one, as GEN says.
	fakeGo := `if [ "$1 $2" = "generate ./..." ]; then
  case "$GEN" in
    modify) echo changed >> docs/coverage/aws.md ;;
    add) echo new > docs/coverage/gcp.md ;;
  esac
fi`

	for _, mode := range []string{"none", "modify", "add"} {
		dir, _ := gitRepo(t, map[string]string{"docs/coverage/aws.md": "aws\n", "go.mod": "module m\n"})

		// A red go mod tidy before it leaves its changes.
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module untidy\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		r := stepRun{script: st.Run, dir: dir, env: map[string]string{"GEN": mode}, tools: map[string]string{"go": fakeGo}}.run(t)

		if !slices.Contains(r.calls, "go generate ./...") {
			out = append(out, fmt.Sprintf("the %q step does not run go generate ./...", generateJobName))
		}

		if (r.code == 0) != (mode == "none") {
			out = append(out, fmt.Sprintf("the %q step exits %d when go generate changes %s", generateJobName, r.code, mode))
		}
	}

	return out
}

// TestGeneratedFilesFreshCatches proves the Generate guard on breaks of the
// step.
func TestGeneratedFilesFreshCatches(t *testing.T) {
	t.Parallel()

	path := filepath.Join(repo(t).root, ciFile)

	if p := checkGenerate(t, readCI(t, path)); len(p) > 0 {
		t.Fatalf("the real workflow fails: %v", p)
	}

	for name, tc := range map[string]struct {
		from, to, want string
	}{
		"starts-untidy":    {"git checkout -q -- .\n", "", "exits 1 when go generate changes none"},
		"report-only":      {"exit 1", "exit 0", "exits 0 when go generate changes modify"},
		"tracked-only":     {`changed="$(git status --porcelain)"`, `changed="$(git diff --name-only)"`, "exits 0 when go generate changes add"},
		"generate-nothing": {"go generate ./...\n", "go generate ./internal/coveragegen\n", "does not run go generate ./..."},
	} {
		t.Run(name, func(t *testing.T) {
			wf := readCI(t, path)
			editJob(&wf, generateJobName, func(j *ciJob) {
				editRunSteps(j, "go generate", func(st *ciStep) {
					if !strings.Contains(st.Run, tc.from) {
						t.Fatalf("the Generate step has no %q", tc.from)
					}

					st.Run = strings.Replace(st.Run, tc.from, tc.to, 1)
				})
			})

			if p := checkGenerate(t, wf); !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems = %v, want one with %q", p, tc.want)
			}
		})
	}
}
