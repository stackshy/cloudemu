package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// jsonRun builds go test -json output: each entry is action, test, output.
func jsonRun(lines ...[3]string) string {
	var b strings.Builder

	for _, l := range lines {
		b.WriteString(`{"Action":"` + l[0] + `","Package":"p","Test":"` + l[1] + `","Output":"` + l[2] + `"}` + "\n")
	}

	return b.String()
}

func TestCheck(t *testing.T) {
	passing := [][3]string{
		{"run", "TestA", ""},
		{"run", "TestA/one", ""},
		{"pass", "TestA/one", ""},
		{"run", "TestA/two", ""},
		{"pass", "TestA/two", ""},
		{"pass", "TestA", ""},
		{"run", "TestB", ""},
		{"output", "TestB", "    x_test.go:9: servetest-skip(other-leg): leg aws, this job runs gcp"},
		{"skip", "TestB", ""},
		{"pass", "", ""},
	}

	for name, tc := range map[string]struct {
		run     string
		minimum int
		passed  int
		want    string // a problem containing this, or "" for none
	}{
		"rows only, parents not counted": {jsonRun(passing...), 2, 2, ""},
		"below the minimum":              {jsonRun(passing...), 3, 2, "2 rows passed, want at least 3"},
		"no tests to run": {jsonRun([3]string{"output", "", "testing: warning: no tests to run"},
			[3]string{"pass", "", ""}), 1, 0, "0 rows passed"},
		"tool-missing skip": {jsonRun([3]string{"pass", "TestA", ""},
			[3]string{"output", "TestC", "servetest-skip(tool-missing): aws not found"},
			[3]string{"skip", "TestC", ""}), 1, 1, "servetest-skip(tool-missing)"},
		"heavy skip": {jsonRun([3]string{"pass", "TestA", ""},
			[3]string{"output", "TestC", "servetest-skip(heavy): set CLOUDEMU_HEAVY=1"},
			[3]string{"skip", "TestC", ""}), 1, 1, "servetest-skip(heavy)"},
		"bare skip": {jsonRun([3]string{"pass", "TestA", ""},
			[3]string{"output", "TestC", "builds and execs a binary; skipped in -short"},
			[3]string{"skip", "TestC", ""}), 1, 1, "skipped without a servetest marker"},
		"failed row":     {jsonRun([3]string{"pass", "TestA", ""}, [3]string{"fail", "TestC", ""}), 1, 1, "p TestC failed"},
		"failed package": {jsonRun([3]string{"pass", "TestA", ""}, [3]string{"fail", "", ""}), 1, 1, "package p failed"},
		"other-mode skip": {jsonRun([3]string{"pass", "TestA", ""},
			[3]string{"output", "TestC", "servetest-skip(other-mode): needs the image"},
			[3]string{"skip", "TestC", ""}), 1, 1, ""},
	} {
		t.Run(name, func(t *testing.T) {
			rep, err := check(strings.NewReader("go: downloading x\n"+tc.run), tc.minimum)
			if err != nil {
				t.Fatal(err)
			}

			if rep.passed != tc.passed {
				t.Errorf("passed = %d, want %d", rep.passed, tc.passed)
			}

			got := strings.Join(rep.problems, "\n")

			switch {
			case tc.want == "" && got != "":
				t.Errorf("problems = %s, want none", got)
			case tc.want != "" && !strings.Contains(got, tc.want):
				t.Errorf("problems = %q, want one with %q", got, tc.want)
			}
		})
	}
}

func TestCheckNoEvents(t *testing.T) {
	if _, err := check(strings.NewReader("FAIL\n"), 1); err == nil {
		t.Fatal("a file with no go test -json events passed")
	}
}

func TestRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.json")
	if err := os.WriteFile(path, []byte(jsonRun([3]string{"pass", "TestA", ""}, [3]string{"pass", "", ""})), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GITHUB_STEP_SUMMARY", filepath.Join(t.TempDir(), "summary.md"))

	var out, errOut bytes.Buffer

	if code := run([]string{"-rows", "no-such-step/aws", path}, &out, &errOut); code != 2 {
		t.Errorf("an unknown step exits %d, want 2", code)
	}

	if code := run([]string{path}, &out, &errOut); code != 2 {
		t.Errorf("no -rows exits %d, want 2", code)
	}

	floors, err := parseRows(rowsFile)
	if err != nil {
		t.Fatal(err)
	}

	for key, n := range floors {
		if n > 1 {
			if code := run([]string{"-rows", key, path}, &out, &errOut); code != 1 {
				t.Errorf("one row against %s (minimum %d) exits %d, want 1", key, n, code)
			}

			break
		}
	}

	summary, err := os.ReadFile(os.Getenv("GITHUB_STEP_SUMMARY"))
	if err != nil || !strings.Contains(string(summary), "1 rows passed") {
		t.Errorf("job summary = %q, %v; want the rows count", summary, err)
	}
}

func TestParseRows(t *testing.T) {
	if _, err := parseRows(rowsFile); err != nil {
		t.Fatalf("rows.txt: %v", err)
	}

	for name, text := range map[string]string{
		"zero":      "realuser-binary/aws 0\n",
		"not a num": "realuser-binary/aws many\n",
		"twice":     "a/b 1\na/b 2\n",
		"one field": "a/b\n",
	} {
		if _, err := parseRows(text); err == nil {
			t.Errorf("%s: parseRows(%q) passed", name, text)
		}
	}
}

func TestAllowedSkips(t *testing.T) {
	if got := strings.Join(allowedSkips(), ","); got != "other-leg,other-mode" {
		t.Fatalf("allowed skips %s: only a test of another leg or mode may skip in CI", got)
	}
}
