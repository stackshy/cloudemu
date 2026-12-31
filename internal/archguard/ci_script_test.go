package archguard

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

// ciExpr matches a GitHub Actions expression in a run script.
var ciExpr = regexp.MustCompile(`\$\{\{\s*(.*?)\s*\}\}`)

// stepRun is one run of a step script by bash, the way GitHub runs a step
// with no shell: (bash -e).
type stepRun struct {
	script string            // the step's run text
	exprs  map[string]string // value of each ${{ ... }} expression
	dir    string            // working directory
	env    map[string]string // added to the environment
	tools  map[string]string // fake commands: name -> sh body, first on PATH
}

// result is what a step run did: its exit code, output and the calls the
// fake commands logged, one "<name> <args>" line each.
type result struct {
	code   int
	output string
	calls  []string
}

// substitute replaces every expression of script, and fails on one exprs
// does not name, so a new expression in a step makes its guard learn it.
func substitute(script string, exprs map[string]string) (string, error) {
	var missing []string

	out := ciExpr.ReplaceAllStringFunc(script, func(m string) string {
		key := ciExpr.FindStringSubmatch(m)[1]

		v, ok := exprs[key]
		if !ok {
			missing = append(missing, key)
		}

		return v
	})

	if len(missing) > 0 {
		return "", fmt.Errorf("the script uses expressions the guard does not model: %v", missing)
	}

	return out, nil
}

// run runs the step. A missing bash fails the test: the guards that run CI
// scripts must not skip.
func (r stepRun) run(t *testing.T) result {
	t.Helper()

	script, err := substitute(r.script, r.exprs)
	if err != nil {
		t.Fatal(err)
	}

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("the CI script guards need bash: %v", err)
	}

	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	logFile := filepath.Join(tmp, "calls.log")

	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}

	for name, body := range r.tools {
		sh := "#!/bin/sh\nprintf '%s %s\\n' " + shellQuote(name) + ` "$*" >> "$FAKE_LOG"` + "\n" + body + "\n"
		if err := writeProgram(filepath.Join(bin, name), sh); err != nil {
			t.Fatal(err)
		}
	}

	file := filepath.Join(tmp, "step.sh")
	if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bash, "--noprofile", "--norc", "-e", file) //nolint:gosec // the CI step under test
	cmd.Dir = r.dir

	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE_LOG="+logFile)
	// The jobs run these tests with variables of their own set, which would
	// decide what the step under test runs.
	cmd.Env = append(cmd.Env, "CLOUDS=", "BASE_REF=", "SUBSET=", "SKIP=")

	for k, v := range r.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}

	out, err := cmd.CombinedOutput()

	res := result{output: string(out)}

	if ee, ok := err.(*exec.ExitError); ok {
		res.code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run the step: %v", err)
	}

	if b, rerr := os.ReadFile(logFile); rerr == nil {
		res.calls = strings.Split(strings.TrimSpace(string(b)), "\n")
	}

	return res
}

// writeProgram writes a script that is started right after. It holds off every
// fork of this process meanwhile: a child of a parallel test would inherit the
// file while it is open for writing, and Linux does not run a program that
// anyone has open for writing (ETXTBSY, which bash turns into exit code 126).
func writeProgram(path, script string) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()

	return os.WriteFile(path, []byte(script), 0o755) //nolint:gosec // an executable fake command
}

// TestFakeCommandsStartInParallel runs steps side by side, each with a fake
// command written just before: every one of them must start.
func TestFakeCommandsStartInParallel(t *testing.T) {
	t.Parallel()

	const workers, steps = 16, 25

	for range workers {
		t.Run("steps", func(t *testing.T) {
			t.Parallel()

			for range steps {
				r := stepRun{script: "fake", dir: t.TempDir(), tools: map[string]string{"fake": "exit 0"}}.run(t)
				if r.code != 0 {
					t.Fatalf("the fake command exited %d: %s", r.code, r.output)
				}
			}
		})
	}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// runStepOf returns the run text of the step of job jobName whose run
// contains marker, or fails.
func runStepOf(t *testing.T, wf ciWorkflow, jobName, marker string) (ciJob, ciStep) {
	t.Helper()

	id := jobByName(wf, jobName)
	if id == "" {
		t.Fatalf("no job named %q", jobName)
	}

	j := wf.Jobs[id]

	for _, st := range j.Steps {
		if strings.Contains(st.Run, marker) {
			return j, st
		}
	}

	t.Fatalf("job %q has no step that runs %q", jobName, marker)

	return j, ciStep{}
}

// gitRepo makes a git repository in a new directory with one commit per
// entry of commits (path -> content; an empty content removes the path) and
// returns the directory and the commit ids.
func gitRepo(t *testing.T, commits ...map[string]string) (string, []string) {
	t.Helper()

	dir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=guard", "-c", "user.email=guard@example.invalid",
			"-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}

		return strings.TrimSpace(string(out))
	}

	git("init", "-q", "-b", "main")

	var ids []string

	for _, files := range commits {
		for path, content := range files {
			full := filepath.Join(dir, filepath.FromSlash(path))
			if content == "" {
				if err := os.Remove(full); err != nil {
					t.Fatal(err)
				}

				continue
			}

			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		git("add", "-A")
		git("commit", "-q", "--allow-empty", "-m", "c")
		ids = append(ids, git("rev-parse", "HEAD"))
	}

	return dir, ids
}

// TestStepRunIgnoresTheJobsValues: CLOUDS and BASE_REF of the job that runs the
// tests do not reach the step under test, and those of the test do.
func TestStepRunIgnoresTheJobsValues(t *testing.T) {
	t.Setenv("CLOUDS", "none")
	t.Setenv("BASE_REF", "master")

	st := stepRun{script: `echo "clouds=[$CLOUDS] base=[$BASE_REF]"`, dir: t.TempDir()}
	if out := st.run(t).output; !strings.Contains(out, "clouds=[] base=[]") {
		t.Fatalf("the step got the values of the job: %s", out)
	}

	st.env = map[string]string{"CLOUDS": "aws", "BASE_REF": "development"}
	if out := st.run(t).output; !strings.Contains(out, "clouds=[aws] base=[development]") {
		t.Fatalf("the step did not get the values of the test: %s", out)
	}
}
