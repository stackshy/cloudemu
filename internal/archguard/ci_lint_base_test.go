package archguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestLintComparesWithTheTestedBase runs the lint step in a checkout whose
// base branch moved on after the merge commit was made. It must lint against
// the commit that the checkout was merged onto, and fail for an unknown base.
func TestLintComparesWithTheTestedBase(t *testing.T) {
	repo, tools := t.TempDir(), t.TempDir()

	git := func(args ...string) string {
		t.Helper()

		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)

		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}

		return strings.TrimSpace(string(out))
	}

	git("init", "-q", "-b", "base")
	git("commit", "-q", "--allow-empty", "-m", "tested base")
	onto := git("rev-parse", "HEAD")

	git("checkout", "-q", "-b", "change")
	git("commit", "-q", "--allow-empty", "-m", "change")
	git("checkout", "-q", "--detach", onto)
	git("merge", "-q", "--no-ff", "-m", "merge", "change")
	merge := git("rev-parse", "HEAD")

	git("checkout", "-q", "base")
	git("commit", "-q", "--allow-empty", "-m", "landed later")
	git("checkout", "-q", "--detach", merge)

	writeTool(t, filepath.Join(tools, "go"), `echo "`+tools+`"`)
	writeTool(t, filepath.Join(tools, "bin", "golangci-lint"), `echo "$@"`)

	lint := func(base string) (string, error) {
		cmd := exec.Command("bash", "-e", "-c", lintCommand)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "BASE="+base, "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"))

		out, err := cmd.Output()

		return string(out), err
	}

	out, err := lint("base")
	if err != nil {
		t.Fatal(err)
	}

	if want := "--new-from-rev=" + onto + " "; !strings.Contains(out, want) {
		t.Errorf("lint ran with %q, want %s", out, want)
	}

	if out, err := lint(noQueueBase); err == nil {
		t.Errorf("lint passed without a base commit: %q", out)
	}
}

func writeTool(t *testing.T, path, script string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}
