package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stackshy/cloudemu/v2/internal/servetest/rowset"
)

// rowsOf returns the counted rows that passed in a go test -json file.
func rowsOf(t *testing.T, file, counted string) []string {
	t.Helper()

	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	final, _, _, err := readEvents(f)
	if err != nil {
		t.Fatal(err)
	}

	return passedRows(final, counted)
}

// TestRowName: a row is listed by its directory, whichever path its module has.
func TestRowName(t *testing.T) {
	for pkg, want := range map[string]string{
		"github.com/stackshy/cloudemu/v2/cmd/cloudemu":              "cmd/cloudemu:TestA",
		"github.com/stackshy/cloudemu/v2/contrib/server":            "contrib/server:TestA",
		"github.com/stackshy/cloudemu/contrib/realengine/functions": "contrib/realengine/functions:TestA",
	} {
		if got := rowName(testKey{pkg: pkg, test: "TestA"}); got != want {
			t.Errorf("%s: %q, want %q", pkg, got, want)
		}
	}
}

// TestCheckFileComparesRows proves a step passes only with exactly its listed
// rows: a lost row fails though a new one keeps the count, a skipped one
// fails, and an unlisted one fails but in the nightly, where it warns.
func TestCheckFileComparesRows(t *testing.T) {
	pass := func(name string) [3]string { return [3]string{"pass", name, ""} }
	two := []string{"p:TestA", "p:TestB/x"}

	for name, tc := range map[string]struct {
		key    string
		run    string
		listed []string
		code   int
		want   []string // the output holds each of these
	}{
		"exact": {"realuser-binary/aws", jsonRun(pass("TestA"), pass("TestB/x"), pass("TestB")), two, exitOK,
			[]string{"2 rows passed (2 listed, minimum 2)"}},
		"replaced": {"realuser-binary/aws", jsonRun(pass("TestA"), pass("TestB/y"), pass("TestB")), two, exitProblems, []string{
			"missing row: p:TestB/x", "::error::1 rows listed for realuser-binary/aws did not run",
			"unlisted row: p:TestB/y", "::error::1 rows passed that internal/servetest/runcheck/rows/realuser-binary/aws.txt does not list",
		}},
		"skipped": {"realuser-binary/aws", jsonRun(pass("TestC"), pass("TestB/x"), pass("TestB"),
			[3]string{"output", "TestA", "servetest-skip(other-leg): leg gcp"}, [3]string{"skip", "TestA", ""}),
			append(slices.Clone(two), "p:TestC"), exitProblems, []string{"missing row: p:TestA"}},
		"split into subtests": {"realuser-binary/aws", jsonRun(pass("TestA/1"), pass("TestA"), pass("TestB/x"), pass("TestB")),
			[]string{"p:TestA", "p:TestA/1", "p:TestB/x"}, exitOK, nil},
		"nightly unlisted": {"nightly-image/aws", jsonRun(pass("TestA"), pass("TestB/x"), pass("TestC")), two, exitOK,
			[]string{"unlisted row: p:TestC", "::warning::1 rows passed"}},
		"nightly missing": {"nightly-image/aws", jsonRun(pass("TestA"), pass("TestC")), two, exitProblems,
			[]string{"missing row: p:TestB/x"}},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "run.json")
			if err := os.WriteFile(file, []byte(tc.run), 0o600); err != nil {
				t.Fatal(err)
			}

			var out, errOut bytes.Buffer

			if code := checkFile(file, wanted{name: tc.key, key: tc.key, minimum: 2, rows: tc.listed}, &out, &errOut); code != tc.code {
				t.Errorf("exit %d, want %d: %s%s", code, tc.code, out.String(), errOut.String())
			}

			for _, w := range tc.want {
				if !strings.Contains(out.String(), w) {
					t.Errorf("output = %q, want %q in it", out.String(), w)
				}
			}
		})
	}
}

// TestEveryStepHasRows keeps rows.txt and rows/ in step: each step and leg
// with a minimum has a list, and each list is well formed and has a minimum.
func TestEveryStepHasRows(t *testing.T) {
	floors, err := parseRows(rowsFile)
	if err != nil {
		t.Fatal(err)
	}

	for _, key := range slices.Sorted(maps.Keys(floors)) {
		if _, err := listedRows(rowLists, key); err != nil {
			t.Error(err)
		}
	}

	files, err := fs.Glob(rowLists, "rows/*/*"+rowsExt)
	if err != nil {
		t.Fatal(err)
	}

	for _, f := range files {
		if key := strings.TrimSuffix(strings.TrimPrefix(f, rowsRoot+"/"), rowsExt); floors[key] == 0 {
			t.Errorf("%s: rows.txt has no minimum for %s, so no CI step reads this list", f, key)
		}
	}
}

func TestParseRowNames(t *testing.T) {
	if rows, err := parseRowNames("a:TestA\na:TestB/x\n"); err != nil || len(rows) != 2 {
		t.Fatalf("parseRowNames = %q, %v", rows, err)
	}

	for name, text := range map[string]string{
		"unsorted": "a:TestB\na:TestA\n",
		"twice":    "a:TestA\na:TestA\n",
		"no test":  "a:\n",
		"no pkg":   "TestA\n",
		"blank":    "a:TestA\n\na:TestB\n",
		"space":    "a:TestA 1\n",
	} {
		if _, err := parseRowNames(text); err == nil {
			t.Errorf("%s: parseRowNames(%q) passed", name, text)
		}
	}
}

// TestNightlyRunsRealUserRows proves a nightly step needs the cmd/cloudemu
// rows of its Real-user step without listing them again.
func TestNightlyRunsRealUserRows(t *testing.T) {
	lists := fstest.MapFS{
		"rows/realuser-image/aws.txt": {Data: []byte("cmd/cloudemu:TestCLI\ninternal/servetest:TestPorts\n")},
		"rows/nightly-image/aws.txt":  {Data: []byte("cmd/cloudemu:TestAll\n")},
	}

	rows, err := listedRows(lists, "nightly-image/aws")
	if got := strings.Join(rows, " "); err != nil || got != "cmd/cloudemu:TestAll cmd/cloudemu:TestCLI" {
		t.Errorf("nightly-image/aws lists %q, %v", got, err)
	}

	if _, err := listedRows(lists, "terraform/oci"); err == nil {
		t.Error("a step with no list passed")
	}
}

// TestHalvesHoldEveryRow wants the two halves of a Terraform leg to ask for
// each row of the leg once.
func TestHalvesHoldEveryRow(t *testing.T) {
	floors, err := parseRows(rowsFile)
	if err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{"terraform/aws-serve", "terraform/aws-inprocess", "terraform/azure"} {
		whole, err := wantedRows(rowLists, floors, key, nil)
		if err != nil {
			t.Fatal(err)
		}

		var rows []string

		for _, h := range rowset.Halves() {
			half, err := wantedRows(rowLists, floors, fmt.Sprintf("%s-%d", key, h), nil)
			if err != nil {
				t.Fatal(err)
			}

			if half.minimum != len(half.rows) || half.key != key {
				t.Errorf("half %d of %s wants at least %d of %d rows of %s", h, key, half.minimum, len(half.rows), half.key)
			}

			rows = append(rows, half.rows...)
		}

		if slices.Sort(rows); !slices.Equal(rows, whole.rows) {
			t.Errorf("the halves of %s ask for %d rows, the leg has %d", key, len(rows), len(whole.rows))
		}
	}

	for _, key := range []string{"terraform/oci-1", "terraform/mars-1", "terraform/aws-serve-3"} {
		if got, err := wantedRows(rowLists, floors, key, nil); err == nil {
			t.Errorf("%s asks for %d rows, want an error", key, len(got.rows))
		}
	}
}

// TestSkippedRowsAreNotAsked wants a run with -skip to need each row the
// pattern leaves in, and a pattern that leaves none to be an error.
func TestSkippedRowsAreNotAsked(t *testing.T) {
	floors, err := parseRows(rowsFile)
	if err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		skip string
		kept func(row string) bool // nil: an error
	}{
		"terraform/aws-serve": {"^TestTerraformLifecycle$/^(core-services|networking)$", func(row string) bool {
			return !strings.Contains(row, "/core-services/") && !strings.Contains(row, "/networking/")
		}},
		"realuser-binary/aws-state": {"^TestServeStateRoundTrip$/.*/^aws$/^(s3)$", func(row string) bool {
			return !strings.Contains(row, "TestServeStateRoundTrip/") || !strings.Contains(row, "/aws/s3/")
		}},
		"terraform/oci": {"^TestTerraformLifecycle$", nil},
	} {
		left, err := rowset.Compile(tc.skip)
		if err != nil {
			t.Fatal(err)
		}

		whole, err := listedRows(rowLists, name)
		if err != nil {
			t.Fatal(err)
		}

		got, err := wantedRows(rowLists, floors, name, left)
		if tc.kept == nil {
			if err == nil {
				t.Errorf("%s with every row left out asks for %d rows, want an error", name, len(got.rows))
			}

			continue
		}

		want := slices.DeleteFunc(slices.Clone(whole), func(r string) bool { return !tc.kept(r) })
		if err != nil || !slices.Equal(got.rows, want) || got.minimum != len(want) || len(want) == len(whole) {
			t.Errorf("%s asks for %d rows and at least %d, want %d of %d (%v)", name, len(got.rows), got.minimum, len(want), len(whole), err)
		}
	}
}

// TestListedParentIsNotCounted wants a run with -skip to pass when the list
// names a test next to its subtests: the test must run, but only its subtests
// count toward the minimum. A lost subtest still fails.
func TestListedParentIsNotCounted(t *testing.T) {
	const key = "realuser-binary/gcp"

	lists := fstest.MapFS{"rows/" + key + ".txt": {Data: []byte(
		"p:TestCLI/CL5\np:TestCLI/CL5-b\np:TestCLI/CL5/disk/a\np:TestCLI/CL5/ls\np:TestState/s3\n")}}

	pass := func(name string) [3]string { return [3]string{"pass", name, ""} }
	ran := [][3]string{pass("TestCLI/CL5"), pass("TestCLI/CL5-b"), pass("TestCLI/CL5/disk/a"), pass("TestCLI/CL5/disk"), pass("TestCLI")}

	for name, tc := range map[string]struct {
		skip    string
		run     string
		minimum int
		code    int
		want    string // in the output
	}{
		"all ran": {"^TestState$", jsonRun(append(slices.Clone(ran), pass("TestCLI/CL5/ls"))...), 3, exitOK,
			"3 rows passed (4 listed, minimum 3)"},
		"subtest lost": {"^TestState$", jsonRun(ran...), 3, exitProblems, "missing row: p:TestCLI/CL5/ls"},
		"subtests left out": {"^TestState$|^TestCLI$/^CL5$/.", jsonRun(pass("TestCLI/CL5"), pass("TestCLI/CL5-b"), pass("TestCLI")), 2, exitOK,
			"2 rows passed (2 listed, minimum 2)"},
	} {
		t.Run(name, func(t *testing.T) {
			left, err := rowset.Compile(tc.skip)
			if err != nil {
				t.Fatal(err)
			}

			want, err := wantedRows(lists, map[string]int{key: 1}, key, left)
			if err != nil || want.minimum != tc.minimum {
				t.Fatalf("wants at least %d of %q, want %d (%v)", want.minimum, want.rows, tc.minimum, err)
			}

			file := filepath.Join(t.TempDir(), "run.json")
			if err := os.WriteFile(file, []byte(tc.run), 0o600); err != nil {
				t.Fatal(err)
			}

			var out, errOut bytes.Buffer

			if code := checkFile(file, want, &out, &errOut); code != tc.code || !strings.Contains(out.String(), tc.want) {
				t.Errorf("exit %d, want %d and %q: %s%s", code, tc.code, tc.want, out.String(), errOut.String())
			}
		})
	}
}

func TestRowsKey(t *testing.T) {
	for in, want := range map[string]string{
		"realuser-aws-json/binary.json":                   "realuser-binary/aws",
		"realuser-other-json/kubectl.json":                "realuser-kubectl/other",
		"realuser-image-aws-json/image.json":              "realuser-image/aws",
		"realuser-image-other-json/terraform.json":        "realuser-terraform/other",
		"realuser-nightly-gcp-json/nightly-image.json":    "nightly-image/gcp",
		"terraform-aws-inprocess-json/terraform.json":     "terraform/aws-inprocess",
		"terraform-aws-serve-2-json/terraform.json":       "terraform/aws-serve",
		"contrib-testcontainers-json/testcontainers.json": "contrib-testcontainers/all",
		"cloudemu-image/image.json":                       "",
	} {
		artifact, file, _ := strings.Cut(in, "/")
		if got, err := rowsKey(artifact, file); got != want || (err != nil) != (want == "") {
			t.Errorf("rowsKey(%s) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// TestUpdateRows proves -update adds the rows a run passed, keeps a listed row
// the run lost, drops a row its subtests replace, and lists a nightly row only
// when the Real-user step does not have it.
func TestUpdateRows(t *testing.T) {
	artifacts, root := t.TempDir(), t.TempDir()

	write := func(dir, name, text string) {
		t.Helper()

		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	events := func(tests ...string) string {
		var b strings.Builder
		for _, name := range tests {
			b.WriteString(`{"Action":"pass","Package":"` + modulePath + `cmd/cloudemu","Test":"` + name + `"}` + "\n")
		}

		return b.String()
	}

	write(root, "rows/realuser-image/aws.txt", "cmd/cloudemu:TestA\ncmd/cloudemu:TestLost\n")
	write(artifacts, "realuser-aws-json/image.json", events("TestA/x", "TestA", "TestB")+`{"Action":"skip","Package":"p","Test":"TestSkipped"}`+"\n")
	write(artifacts, "realuser-nightly-aws-json/nightly-image.json", events("TestB", "TestNight"))

	floors := map[string]int{"realuser-image/aws": 1, "nightly-image/aws": 1}

	var out bytes.Buffer
	if err := updateRows(artifacts, root, floors, &out); err != nil {
		t.Fatal(err)
	}

	for key, want := range map[string]string{
		"realuser-image/aws": "cmd/cloudemu:TestA/x\ncmd/cloudemu:TestB\ncmd/cloudemu:TestLost\n",
		"nightly-image/aws":  "cmd/cloudemu:TestNight\n",
	} {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rowsPath(key))))
		if err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; want %q", key, b, err, want)
		}
	}

	write(artifacts, "realuser-mars-json/image.json", events("TestA"))

	if err := updateRows(artifacts, root, floors, &out); err == nil {
		t.Error("an artifact of an unknown leg passed")
	}

	if err := updateRows(t.TempDir(), root, floors, &out); err == nil {
		t.Error("a directory without artifacts passed")
	}
}
