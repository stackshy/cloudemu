package main

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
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
			rep, err := check(strings.NewReader("go: downloading x\n"+tc.run), tc.minimum, "")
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
	if _, err := check(strings.NewReader("FAIL\n"), 1, ""); err == nil {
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

	if code := run([]string{"-rows", "terraform/oci", "-update", t.TempDir()}, &out, &errOut); code != 2 {
		t.Errorf("-rows with -update exits %d, want 2", code)
	}

	floors, err := parseRows(rowsFile)
	if err != nil {
		t.Fatal(err)
	}

	// A step that counts every row, so the summary says "1 rows passed"; the
	// Terraform steps count only TestTerraformLifecycle rows. Sorted, so the
	// pick does not depend on map order.
	keys := slices.Sorted(maps.Keys(floors))
	for _, key := range keys {
		step, _, _ := strings.Cut(key, "/")
		if n := floors[key]; n > 1 && countedTests()[step] == "" {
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

func TestCountedTests(t *testing.T) {
	want := map[string]string{"terraform": "TestTerraformLifecycle", "realuser-terraform": "TestTerraformLifecycle"}

	if got := countedTests(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("counted tests %v, want %v: a Terraform floor counts only lifecycle steps", got, want)
	}
}

// lifecycleRun builds a Terraform leg's go test -json output: fixtures rows
// of TestTerraformLifecycle on backend b with every step, the first one cut
// to init when cut is set, and the leg's guard and unit tests (22 to 24 in
// each leg of CI run 51803638312), which pass whatever the fixtures do.
func lifecycleRun(fixtures, noImport int, b string, cut bool) string {
	steps := []string{"init", "apply", "plan", "update", "plan-after-update", "import", "snapshot-restore", "persist-restart",
		"destroy", "import-missing"}
	if b == "inprocess" {
		steps = []string{"init", "apply", "plan", "update", "plan-after-update", "import", "destroy", "import-missing"}
	}

	var lines [][3]string

	for i := range 24 {
		lines = append(lines, [3]string{"pass", fmt.Sprintf("TestGuard%d", i), ""})
	}

	for f := range fixtures {
		row := fmt.Sprintf("TestTerraformLifecycle/fixture-%d/%s", f, b)

		for i, s := range steps {
			if cut && f == 0 && i > 0 {
				break
			}

			if s == "import" && f >= fixtures-noImport {
				continue
			}

			lines = append(lines, [3]string{"pass", row + "/" + s, ""})
		}

		lines = append(lines, [3]string{"pass", row, ""}, [3]string{"pass", fmt.Sprintf("TestTerraformLifecycle/fixture-%d", f), ""})
	}

	lines = append(lines, [3]string{"pass", "TestTerraformLifecycle", ""}, [3]string{"pass", "", ""})

	return jsonRun(lines...)
}

// fixturesWithoutImport counts, by floor, the fixtures whose Steps leave out
// the import in contrib/terraform/lifecycle_test.go (aws-lambda-layer,
// gcp-cloudasset, azure-disk).
func fixturesWithoutImport() map[string]int {
	return map[string]int{"terraform/aws-inprocess": 1, "terraform/aws-serve": 1, "terraform/gcp": 1, "terraform/azure": 1}
}

// TestTerraformFloorsCountLifecycleSteps runs every Terraform floor of
// rows.txt on a leg whose rows all pass and on the same leg with one fixture
// cut to init: the first passes, the second fails, though the guard and unit
// tests alone still reach the old every-row count.
func TestTerraformFloorsCountLifecycleSteps(t *testing.T) {
	floors, err := parseRows(rowsFile)
	if err != nil {
		t.Fatal(err)
	}

	var checked int

	for key, floor := range floors {
		step, leg, _ := strings.Cut(key, "/")
		if countedTests()[step] == "" {
			continue
		}

		checked++

		b, perFixture := "serve", 10
		if leg == "aws-inprocess" {
			b, perFixture = "inprocess", 8
		}

		noImport := fixturesWithoutImport()[key]
		if (floor+noImport)%perFixture != 0 {
			t.Errorf("%s: minimum %d is not a number of fixtures times their %d steps, less %d imports", key, floor, perFixture, noImport)

			continue
		}

		fixtures := (floor + noImport) / perFixture
		dir := t.TempDir()
		full, cut := filepath.Join(dir, "full.json"), filepath.Join(dir, "cut.json")

		if err := os.WriteFile(full, []byte(lifecycleRun(fixtures, noImport, b, false)), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(cut, []byte(lifecycleRun(fixtures, noImport, b, true)), 0o600); err != nil {
			t.Fatal(err)
		}

		var out, errOut bytes.Buffer

		want := wanted{name: key, key: key, minimum: floor, rows: rowsOf(t, full, countedTests()[step])}

		if code := checkFile(full, want, &out, &errOut); code != exitOK {
			t.Errorf("%s: every lifecycle step passed, exit %d: %s%s", key, code, out.String(), errOut.String())
		}

		out.Reset()

		if code := checkFile(cut, want, &out, &errOut); code != exitProblems ||
			!strings.Contains(out.String(), "rows of TestTerraformLifecycle passed, want at least") {
			t.Errorf("%s: a fixture cut to init exits %d, want %d with a minimum problem: %s", key, code, exitProblems, out.String())
		}

		f, err := os.Open(cut)
		if err != nil {
			t.Fatal(err)
		}

		if rep, err := check(f, floor, ""); err != nil || len(rep.problems) > 0 {
			t.Errorf("%s: counting every row should pass the cut run (the gap this closes), got %v %v", key, rep.problems, err)
		}

		f.Close()
	}

	if checked == 0 {
		t.Fatal("rows.txt has no Terraform floor")
	}
}
