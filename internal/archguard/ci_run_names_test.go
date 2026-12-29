package archguard

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestGuardRunNamesMatchTests: every go test line in ci.yml with -run or
// -skip names tests that exist. Each alternative of the pattern matches a test
// function in the packages of the line, and with -run each package it lists
// has a match: go test exits 0 when a pattern matches nothing, so a renamed
// test would leave CI without a word. A value the shell computes is read up to
// its first subtest; a package list or directory it computes stands for every
// module under contrib.
func TestGuardRunNamesMatchTests(t *testing.T) {
	t.Parallel()

	root := repo(t).root

	for _, p := range checkRunNames(t, readCI(t, filepath.Join(root, ciFile)), root) {
		t.Error(p)
	}
}

// testRun is one go test command of the workflow.
type testRun struct {
	dir       string // the module directory, "" for the root
	run, skip string
	pkgs      []string
}

func checkRunNames(t *testing.T, wf ciWorkflow, root string) []string {
	t.Helper()

	var (
		out  []string
		runs int
	)

	for _, j := range wf.Jobs {
		for _, st := range j.Steps {
			for _, r := range testRuns(st) {
				if r.run == "" && r.skip == "" {
					continue
				}

				runs++

				out = append(out, checkRunName(t, root, r)...)
			}
		}
	}

	if runs == 0 {
		out = append(out, "no go test line of the workflow has -run or -skip: testRuns no longer finds them")
	}

	slices.Sort(out)

	return out
}

func checkRunName(t *testing.T, root string, r testRun) []string {
	t.Helper()

	var (
		out []string
		all []string
	)

	for _, pkg := range r.pkgs {
		names := testNames(t, filepath.Join(root, r.dir), pkg)
		all = append(all, names...)

		if r.run != "" && !matchesAny(t, topLevel(r.run), names) {
			out = append(out, fmt.Sprintf("-run %s matches no test in %s: go test passes without running anything there",
				r.run, path.Join(r.dir, pkg)))
		}
	}

	for _, pattern := range []string{r.run, r.skip} {
		// The selection makes the names of $SKIP from the rows themselves.
		if pattern == "" || pattern == "$SKIP" {
			continue
		}

		for _, alt := range alternatives(topLevel(pattern)) {
			if !matchesAny(t, alt, all) {
				out = append(out, fmt.Sprintf("%q in %s matches no test in %v: the test was renamed or removed", alt, pattern, r.pkgs))
			}
		}
	}

	return out
}

// testRuns returns the go test commands of a step.
func testRuns(st ciStep) []testRun {
	var out []testRun

	for _, line := range strings.Split(strings.ReplaceAll(st.Run, "\\\n", " "), "\n") {
		words := shellWords(line)

		at := slices.Index(words, "go")
		if at < 0 {
			continue
		}

		r := testRun{dir: st.WorkingDirectory}
		words = words[at+1:]

		if len(words) > 1 && words[0] == "-C" {
			r.dir, words = words[1], words[2:]
		}

		if len(words) == 0 || words[0] != "test" {
			continue
		}

		r.arguments(words[1:])
		out = append(out, r)
	}

	return out
}

// arguments reads the patterns and the packages of a go test command, up to
// the end of the command. A computed directory or package list becomes every
// contrib module.
func (r *testRun) arguments(words []string) {
	computed := strings.Contains(r.dir, "$")

	for i := 0; i < len(words); i++ {
		switch w := words[i]; {
		case w == "|" || w == "&&" || w == ";" || w == ">":
			i = len(words)
		case w == "-run" && i+1 < len(words):
			i++
			r.run = words[i]
		case w == "-skip" && i+1 < len(words):
			i++
			r.skip = words[i]
		case strings.HasPrefix(w, "."):
			r.pkgs = append(r.pkgs, w)
		case strings.HasPrefix(w, "$"):
			computed = true
		}
	}

	if computed {
		r.dir, r.pkgs = "contrib", []string{"./..."}
	}
}

// shellWords splits a command line at spaces outside quotes and drops the
// quotes and a backslash before a dollar sign.
func shellWords(line string) []string {
	var (
		out   []string
		word  strings.Builder
		quote rune
		open  bool
	)

	for _, c := range line {
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case quote == 0 && (c == '\'' || c == '"'):
			quote, open = c, true
		case quote == 0 && (c == ' ' || c == '\t'):
			if open {
				out = append(out, word.String())
			}

			word.Reset()

			open = false
		default:
			word.WriteRune(c)

			open = true
		}
	}

	if open {
		out = append(out, word.String())
	}

	return out
}

// topLevel is the part of a -run pattern that selects test functions.
func topLevel(pattern string) string {
	name, _, _ := strings.Cut(pattern, "/")

	return name
}

// alternatives splits ^(A|B)$ or A|B into A and B.
func alternatives(pattern string) []string {
	return strings.Split(strings.TrimSuffix(strings.TrimPrefix(strings.Trim(pattern, "^$"), "("), ")"), "|")
}

func matchesAny(t *testing.T, pattern string, names []string) bool {
	t.Helper()

	re, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("a test pattern of %s: %v", ciFile, err)
	}

	return slices.ContainsFunc(names, re.MatchString)
}

var testFunc = regexp.MustCompile(`(?m)^func ((?:Test|Fuzz|Example)\w*)\(`)

// testNames returns the test functions of a package of the module at dir, or
// of the tree under it for a /... pattern, whatever their build tags.
func testNames(t *testing.T, dir, pkg string) []string {
	t.Helper()

	base, tree := strings.CutSuffix(pkg, "/...")
	base = filepath.Join(dir, base)

	var out []string

	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			if p != base && (!tree || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}

			return nil
		}

		if !strings.HasSuffix(p, "_test.go") {
			return nil
		}

		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}

		for _, m := range testFunc.FindAllStringSubmatch(string(b), -1) {
			out = append(out, m[1])
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// TestRunNamesMatchTestsCatches proves the guard on a renamed test, on a
// package without a match and on a stale -skip.
func TestRunNamesMatchTestsCatches(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	for name, text := range map[string]string{
		"a/a_test.go":           "package a\n\nfunc TestSave(t *testing.T) {}\n\nfunc TestLoad(t *testing.T) {}\n",
		"b/b_test.go":           "package b\n\nfunc TestLoad(t *testing.T) {}\n",
		"contrib/x/x_test.go":   "package x\n\nfunc TestLifecycle(t *testing.T) {}\n",
		"contrib/x/s/s_test.go": "package s\n",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for name, tc := range map[string]struct {
		dir, run, want string
	}{
		"ok":              {run: "go test -count=1 -run 'TestSave|TestLoad' ./a | tee x"},
		"ok-anchored":     {run: "go test -run '^(TestSave|TestL.*)$' ./a ./b"},
		"ok-tree":         {run: "go test -run TestLoad ./..."},
		"ok-subtest":      {dir: "contrib/x", run: "go test -run \"TestLifecycle/^(${f})$/serve\" ."},
		"ok-computed":     {run: "go -C \"contrib/$m\" test -skip '^TestLifecycle$' $pkgs"},
		"renamed":         {run: "go test -run 'TestSave|TestGone' ./a", want: `"TestGone" in TestSave|TestGone matches no test`},
		"package-without": {run: "go test -run TestSave ./a ./b", want: "-run TestSave matches no test in b"},
		"stale-skip":      {run: "go -C \"contrib/$m\" test -skip '^TestOld$' $pkgs", want: `"TestOld" in ^TestOld$ matches no test`},
		"no-pattern":      {run: "go test ./a", want: "testRuns no longer finds them"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wf := ciWorkflow{Jobs: map[string]ciJob{"j": {Steps: []ciStep{{Run: tc.run, WorkingDirectory: tc.dir}}}}}
			got := strings.Join(checkRunNames(t, wf, root), "\n")

			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Fatalf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}
