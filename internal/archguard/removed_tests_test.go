package archguard

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// removalSection is the docs/architecture.md section whose table lists the
// tests and rows the owner agreed to remove.
const removalSection = "Owner-approved test removals"

// removedTestsGuard is this file. A base branch without it has no rule yet, so
// the rule starts with the first change after the one that adds it.
const removedTestsGuard = guardPackage + "removed_tests_test.go"

// rowListsDir holds the row names of each step and leg: <step>/<leg>.txt.
const rowListsDir = "internal/servetest/runcheck/rows/"

// realUserStep and nightlyStep start the names of the steps that run the same
// rows in the pull request and in the nightly.
const (
	realUserStep = "realuser-"
	nightlyStep  = "nightly-"
)

var errCatFile = errors.New("git cat-file: unexpected output")

// approvals are the tests and rows the owner agreed to remove, as
// <package>:<test>. An approved test covers its subtests. <package>:* covers
// the tests of a deleted package (coversPackage) and never a CI row.
type approvals map[string]bool

func (a approvals) covers(name string) bool {
	for {
		if a[name] {
			return true
		}

		i := strings.LastIndex(name, "/")
		if i < strings.Index(name, ":") {
			return false
		}

		name = name[:i]
	}
}

// coversPackage reports whether a <dir>:* row covers the tests of dir: only
// while the checkout under root has no Go file directly in dir. Directories
// below it, such as driver, do not count.
func (a approvals) coversPackage(t *testing.T, root, dir string) bool {
	t.Helper()

	if !a[dir+":*"] {
		return false
	}

	files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*.go"))
	if err != nil {
		t.Fatal(err)
	}

	return len(files) == 0
}

// removalRows reads the "Owner-approved test removals" table of doc, a
// revision of docs/architecture.md. A revision without it approves nothing.
func removalRows(doc string) (approvals, error) {
	out := approvals{}

	if !slices.Contains(strings.Split(doc, "\n"), "## "+removalSection) {
		return out, nil
	}

	rows, err := servetest.ParseArchitectureTable(doc, removalSection, "Test", "Owner decision")
	if err != nil {
		return nil, err
	}

	for _, r := range rows {
		out[unquote(r[0])] = true
	}

	return out, nil
}

// checkRowLists reports the rows that a list of base has and the checkout
// lost.
func checkRowLists(t *testing.T, root, base string, approved approvals) []string {
	t.Helper()

	baseLists := map[string][]string{}

	for _, f := range strings.Fields(git(t, root, "ls-tree", "-r", "--name-only", base, "--", rowListsDir)) {
		text, _ := gitShow(t, root, base, f)
		baseLists[rowsKeyOf(f)] = strings.Fields(text)
	}

	return lostRows(baseLists, readRowLists(t, root), approved)
}

func rowsKeyOf(file string) string {
	return strings.TrimSuffix(strings.TrimPrefix(file, rowListsDir), ".txt")
}

// readRowLists reads the row lists of the checkout, keyed <step>/<leg>.
func readRowLists(t *testing.T, root string) map[string][]string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(rowListsDir), "*", "*.txt"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no row lists under %s: %v", rowListsDir, err)
	}

	out := map[string][]string{}

	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}

		rel, err := filepath.Rel(root, f)
		if err != nil {
			t.Fatal(err)
		}

		out[rowsKeyOf(filepath.ToSlash(rel))] = strings.Fields(string(b))
	}

	return out
}

// lostRows lists the rows of base that head lost. A row stays when the list
// has it, or its subtests, when the pull-request step of the same leg has it
// (a nightly step runs those rows too), when the same test is new in
// another leg or package of its step (it moved; one new row pays for one lost
// row), or when the owner approved its removal.
func lostRows(base, head map[string][]string, approved approvals) []string {
	// arrived counts, by step and test, the rows only head has.
	arrived := map[string]int{}

	count := func(lists, other map[string][]string, each func(key, step, row string)) {
		for _, key := range slices.Sorted(maps.Keys(lists)) {
			step, _, _ := strings.Cut(key, "/")

			for _, row := range lists[key] {
				if !slices.Contains(other[key], row) {
					each(key, step, row)
				}
			}
		}
	}

	testOf := func(step, row string) string {
		_, test, _ := strings.Cut(row, ":")

		return step + " " + test
	}

	count(head, base, func(_, step, row string) { arrived[testOf(step, row)]++ })

	var out []string

	count(base, head, func(key, step, row string) {
		sameLeg := realUserStep + strings.TrimPrefix(key, nightlyStep)

		switch {
		case slices.ContainsFunc(head[key], func(r string) bool { return strings.HasPrefix(r, row+"/") }):
		case strings.HasPrefix(key, nightlyStep) && slices.Contains(head[sameLeg], row):
		case approved.covers(row):
		case arrived[testOf(step, row)] > 0:
			arrived[testOf(step, row)]--
		default:
			out = append(out, fmt.Sprintf("%s%s.txt lost the row %s", rowListsDir, key, row))
		}
	})

	return out
}

// testDecl is one test function: the directory of its package, its name and
// its body without layout.
type testDecl struct{ dir, name, body string }

func (d testDecl) String() string { return d.dir + ":" + d.name }

// checkTestFuncs reports the test functions that base has and the checkout
// lost. Only files that differ from base can lose one, so it reads just those.
func checkTestFuncs(t *testing.T, root, base string, approved approvals) []string {
	t.Helper()

	changed := strings.Fields(git(t, root, "diff", "--name-only", "--no-renames", base, "--", "*_test.go") + "\n" +
		git(t, root, "ls-files", "--others", "--exclude-standard", "--", "*_test.go"))
	changed = slices.DeleteFunc(changed, func(f string) bool { return !testsRunIn(path.Dir(f)) })

	var before, after []testDecl

	for f, src := range filesAt(t, root, base, changed) {
		before = append(before, testDecls(t, f, src)...)
	}

	for _, f := range changed {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}

		after = append(after, testDecls(t, f, src)...)
	}

	before = slices.DeleteFunc(before, func(d testDecl) bool { return approved.coversPackage(t, root, d.dir) })

	return lostTests(before, after, approved)
}

// testsRunIn reports whether go test ./... looks into dir: not testdata, vendor
// or a directory whose name starts with a dot or an underscore.
func testsRunIn(dir string) bool {
	return !slices.ContainsFunc(strings.Split(dir, "/"), func(d string) bool {
		return d == "testdata" || d == "vendor" || strings.HasPrefix(d, "_") || strings.HasPrefix(d, ".") && d != "."
	})
}

// testDecls returns the test functions of a file, parsed, so a commented-out
// test does not count.
func testDecls(t *testing.T, file string, src []byte) []testDecl {
	t.Helper()

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, file, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("%s: %v", file, err)
	}

	var out []testDecl

	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil || !testFunc.MatchString("func "+fn.Name.Name+"(") || fn.Name.Name == "TestMain" {
			continue
		}

		body := src[fset.Position(fn.Body.Pos()).Offset:fset.Position(fn.Body.End()).Offset]
		out = append(out, testDecl{path.Dir(file), fn.Name.Name, strings.Join(strings.Fields(string(body)), " ")})
	}

	return out
}

// lostTests lists the tests of before that after lost. A test stays when its
// package still has it, when a test of the same name is new in another
// package (it moved), when a new test has the same body (it was renamed), or
// when the owner approved its removal. One new test pays for one lost test.
func lostTests(before, after []testDecl, approved approvals) []string {
	id := func(d testDecl) string { return d.String() }

	had, has := map[string]bool{}, map[string]bool{}
	for _, d := range before {
		had[id(d)] = true
	}

	for _, d := range after {
		has[id(d)] = true
	}

	lost := slices.DeleteFunc(slices.Clone(before), func(d testDecl) bool { return has[id(d)] || approved.covers(id(d)) })
	added := slices.DeleteFunc(slices.Clone(after), func(d testDecl) bool { return had[id(d)] })

	for _, same := range []func(a, b testDecl) bool{
		func(a, b testDecl) bool { return a.name == b.name },
		func(a, b testDecl) bool { return a.body == b.body },
	} {
		lost = slices.DeleteFunc(lost, func(l testDecl) bool {
			i := slices.IndexFunc(added, func(a testDecl) bool { return same(l, a) })
			if i < 0 {
				return false
			}

			added = slices.Delete(added, i, i+1)

			return true
		})
	}

	out := make([]string, 0, len(lost))
	for _, d := range lost {
		out = append(out, fmt.Sprintf("the test %s is gone", id(d)))
	}

	slices.Sort(out)

	return out
}

func git(t *testing.T, root string, args ...string) string {
	t.Helper()

	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}

	return string(out)
}

// filesAt returns the text at rev of those files that rev has, read by one
// git process.
func filesAt(t *testing.T, root, rev string, files []string) map[string][]byte {
	t.Helper()

	var names strings.Builder
	for _, f := range files {
		names.WriteString(rev + ":" + f + "\n")
	}

	cmd := exec.Command("git", "-C", root, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(names.String())

	b, err := cmd.Output()
	if err != nil {
		t.Fatalf("git cat-file --batch: %v", err)
	}

	out, err := parseBatch(b, files)
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// parseBatch reads the output of git cat-file --batch for files: a header line
// "<object> blob <size>" and the text, or "<name> missing".
func parseBatch(b []byte, files []string) (map[string][]byte, error) {
	out := map[string][]byte{}
	r := bufio.NewReader(bytes.NewReader(b))

	for _, f := range files {
		head, err := r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("%w for %s: %w", errCatFile, f, err)
		}

		fields := strings.Fields(head)
		if fields[len(fields)-1] == "missing" {
			continue
		}

		size, err := strconv.Atoi(fields[len(fields)-1])
		if err != nil {
			return nil, fmt.Errorf("%w for %s: %q", errCatFile, f, head)
		}

		text := make([]byte, size+1) // and the line end after it
		if _, err := io.ReadFull(r, text); err != nil {
			return nil, fmt.Errorf("%w for %s: %w", errCatFile, f, err)
		}

		out[f] = text[:size]
	}

	return out, nil
}

// TestGuardRowListsMatchTests keeps the row lists runcheck reads in step with
// the tests: each row names a test function its package has. A renamed or
// deleted test fails here at once, the rows of the nightly steps included,
// which no pull request runs.
func TestGuardRowListsMatchTests(t *testing.T) {
	t.Parallel()

	root := repo(t).root
	lists := readRowLists(t, root)
	names := map[string][]string{}

	for _, rows := range lists {
		for _, r := range rows {
			pkg, _, _ := strings.Cut(r, ":")
			if names[pkg] == nil {
				names[pkg] = append(testNamesIn(t, root, pkg), "")
			}
		}
	}

	for _, p := range rowsWithoutTest(lists, names) {
		t.Error(p)
	}
}

// testNamesIn returns the tests of the package directory pkg, none when it is
// gone.
func testNamesIn(t *testing.T, root, pkg string) []string {
	t.Helper()

	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(pkg))); err != nil {
		return nil
	}

	return testNames(t, root, pkg)
}

// rowsWithoutTest lists each test function that a row list names and names,
// the tests by package, does not have, once per list.
func rowsWithoutTest(lists, names map[string][]string) []string {
	var out []string

	for _, key := range slices.Sorted(maps.Keys(lists)) {
		for _, r := range lists[key] {
			pkg, test, _ := strings.Cut(r, ":")
			test, _, _ = strings.Cut(test, "/")

			if !slices.Contains(names[pkg], test) {
				out = append(out, fmt.Sprintf("%s%s.txt lists rows of %s:%s, but the package has no such test. If it was renamed or "+
					"moved, change its rows in every list; if it was removed, that needs the owner's approval (%s, %q)",
					rowListsDir, key, pkg, test, servetest.ArchitectureDoc, removalSection))
			}
		}
	}

	return slices.Compact(out)
}

// TestRemovedTestsCatches proves the comparison of test functions: a removed
// test, one moved to a testdata directory, one commented out and one replaced
// by another test are reported; a moved one, a renamed one and an approved
// removal pass, and one new test pays for one lost test.
func TestRemovedTestsCatches(t *testing.T) {
	t.Parallel()

	const (
		copyTest = "func TestCopy(t *testing.T) {\n\tcheck(t, 1)\n}\n"
		listTest = "func TestList(t *testing.T) {\n\tcheck(t, 2)\n}\n"
	)

	base := map[string]string{"s3/a_test.go": copyTest + listTest}

	for name, tc := range map[string]struct {
		head     map[string]string
		approved approvals
		want     []string
	}{
		"same":           {head: base},
		"edited":         {head: map[string]string{"s3/a_test.go": strings.Replace(copyTest, "1", "9", 1) + listTest}},
		"other-file":     {head: map[string]string{"s3/a_test.go": listTest, "s3/b_test.go": copyTest}},
		"removed":        {head: map[string]string{"s3/a_test.go": listTest}, want: []string{"the test s3:TestCopy is gone"}},
		"file-removed":   {head: nil, want: []string{"the test s3:TestCopy is gone", "the test s3:TestList is gone"}},
		"commented-out":  {head: map[string]string{"s3/a_test.go": "/*\n" + copyTest + "*/\n" + listTest}, want: []string{"the test s3:TestCopy is gone"}},
		"moved":          {head: map[string]string{"s3/a_test.go": listTest, "gcs/a_test.go": copyTest}},
		"renamed":        {head: map[string]string{"s3/a_test.go": strings.Replace(copyTest, "TestCopy", "TestCopies", 1) + listTest}},
		"replaced":       {head: map[string]string{"s3/a_test.go": listTest + "func TestNew(t *testing.T) {}\n"}, want: []string{"the test s3:TestCopy is gone"}},
		"approved":       {head: map[string]string{"s3/a_test.go": listTest}, approved: approvals{"s3:TestCopy": true}},
		"other-approved": {head: map[string]string{"s3/a_test.go": listTest}, approved: approvals{"gcs:TestCopy": true}, want: []string{"the test s3:TestCopy is gone"}},
	} {
		decls := func(files map[string]string) []testDecl {
			var out []testDecl
			for _, f := range slices.Sorted(maps.Keys(files)) {
				out = append(out, testDecls(t, f, []byte("package p\n\n"+files[f]))...)
			}

			return out
		}

		if got := lostTests(decls(base), decls(tc.head), tc.approved); !slices.Equal(got, tc.want) {
			t.Errorf("%s: lost = %q, want %q", name, got, tc.want)
		}
	}

	two := []testDecl{{"s3", "TestCopy", "{ a }"}, {"gcs", "TestCopy", "{ b }"}}
	if got := lostTests(two, []testDecl{{"blob", "TestCopy", "{ a }"}}, nil); len(got) != 1 {
		t.Errorf("one new test paid for two lost tests: %q", got)
	}

	for dir, want := range map[string]bool{"providers/aws/s3": true, ".": true, "s3/testdata/src": false, "_old/s3": false, "s3/.old": false} {
		if got := testsRunIn(dir); got != want {
			t.Errorf("testsRunIn(%s) = %v, want %v", dir, got, want)
		}
	}
}

// TestLostRowsCatches proves the comparison of row lists: a lost row and one
// that a new row replaces are reported; an added row, one split into subtests,
// one that moved to another leg or package, one a nightly list hands to the
// pull-request list and an approved removal pass.
func TestLostRowsCatches(t *testing.T) {
	t.Parallel()

	const lost = rowListsDir + "realuser-image/aws.txt lost the row cmd/cloudemu:TestState/aws/s3"

	base := map[string][]string{
		"realuser-image/aws": {"cmd/cloudemu:TestCLI", "cmd/cloudemu:TestState/aws/s3"},
		"realuser-image/gcp": {"cmd/cloudemu:TestCLI"},
		"nightly-image/aws":  {"cmd/cloudemu:TestState/save/aws/s3"},
	}

	for name, tc := range map[string]struct {
		key      string
		rows     []string
		approved approvals
		want     []string
	}{
		"same":     {key: "realuser-image/aws", rows: base["realuser-image/aws"]},
		"added":    {key: "realuser-image/aws", rows: append([]string{"cmd/cloudemu:TestNew"}, base["realuser-image/aws"]...)},
		"lost":     {key: "realuser-image/aws", rows: []string{"cmd/cloudemu:TestCLI"}, want: []string{lost}},
		"replaced": {key: "realuser-image/aws", rows: []string{"cmd/cloudemu:TestCLI", "cmd/cloudemu:TestState/aws/sqs"}, want: []string{lost}},
		"split":    {key: "realuser-image/aws", rows: []string{"cmd/cloudemu:TestCLI", "cmd/cloudemu:TestState/aws/s3/tags"}},
		"package":  {key: "realuser-image/aws", rows: []string{"cmd/cloudemu:TestCLI", "cmd/serve:TestState/aws/s3"}},
		"approved": {key: "realuser-image/aws", rows: []string{"cmd/cloudemu:TestCLI"}, approved: approvals{"cmd/cloudemu:TestState/aws": true}},
		"approved-other": {key: "realuser-image/aws", rows: []string{"cmd/cloudemu:TestCLI"},
			approved: approvals{"cmd/cloudemu:TestState/aws/s": true}, want: []string{lost}},
		"nightly-lost": {key: "nightly-image/aws", want: []string{rowListsDir + "nightly-image/aws.txt lost the row cmd/cloudemu:TestState/save/aws/s3"}},
	} {
		head := maps.Clone(base)
		head[tc.key] = tc.rows

		if got := lostRows(base, head, tc.approved); !slices.Equal(got, tc.want) {
			t.Errorf("%s: lost = %q, want %q", name, got, tc.want)
		}
	}

	moved := maps.Clone(base)
	moved["realuser-image/aws"] = []string{"cmd/cloudemu:TestCLI"}
	moved["realuser-image/gcp"] = []string{"cmd/cloudemu:TestCLI", "cmd/cloudemu:TestState/aws/s3"}

	if got := lostRows(base, moved, nil); len(got) > 0 {
		t.Errorf("a row that moved to another leg: lost = %q", got)
	}

	// Every leg runs TestCLI: dropping it from one leg is a loss, though the
	// other still lists it.
	oneLeg := maps.Clone(base)
	oneLeg["realuser-image/gcp"] = nil

	if got := lostRows(base, oneLeg, nil); len(got) != 1 {
		t.Errorf("a row one leg lost: lost = %q, want one", got)
	}

	handed := maps.Clone(base)
	handed["nightly-image/aws"] = nil
	handed["realuser-image/aws"] = append(slices.Clone(base["realuser-image/aws"]), "cmd/cloudemu:TestState/save/aws/s3")

	if got := lostRows(base, handed, nil); len(got) > 0 {
		t.Errorf("a row the pull request runs now: lost = %q", got)
	}
}

// TestRowsWithoutTestCatches proves a row whose test is gone is reported once
// per list.
func TestRowsWithoutTestCatches(t *testing.T) {
	t.Parallel()

	lists := map[string][]string{"nightly-image/aws": {"cmd:TestOld/a", "cmd:TestOld/b", "cmd:TestState/a"}}

	got := rowsWithoutTest(lists, map[string][]string{"cmd": {"TestState"}})
	if len(got) != 1 || !strings.Contains(got[0], "nightly-image/aws.txt lists rows of cmd:TestOld, but the package has no such test") {
		t.Errorf("problems = %q", got)
	}
}

// TestRemovalRows proves the approvals come from the table of one revision and
// that a revision without it approves nothing.
func TestRemovalRows(t *testing.T) {
	t.Parallel()

	table := "## " + removalSection + "\n\n| Test | Owner decision |\n|---|---|\n"

	for name, tc := range map[string]struct {
		doc  string
		want bool
	}{
		"no-section": {"# Architecture\n", false},
		"empty":      {table, false},
		"listed":     {table + "| `providers/aws/s3:TestCopy` | OD-99 |\n", true},
	} {
		got, err := removalRows(tc.doc)
		if err != nil {
			t.Fatal(err)
		}

		if got.covers("providers/aws/s3:TestCopy/sub") != tc.want {
			t.Errorf("%s: approvals %v, want covered %v", name, got, tc.want)
		}
	}
}

// TestRemovalOfWholePackage proves what a <package>:* row covers: the tests of
// that directory once it has no Go file left, no other directory and no CI row.
func TestRemovalOfWholePackage(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	for _, f := range []string{"services/gone/driver/driver.go", "services/gone/README.md", "services/left/doc.go", "services/other/driver/driver.go"} {
		file := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte("package p\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	approved := approvals{"services/gone:*": true, "services/deleted:*": true, "services/left:*": true}

	for dir, want := range map[string]bool{
		"services/gone":        true,
		"services/deleted":     true,
		"services/left":        false,
		"services/other":       false,
		"services/gone/driver": false,
		"services":             false,
	} {
		if got := approved.coversPackage(t, root, dir); got != want {
			t.Errorf("%s: covered = %v, want %v", dir, got, want)
		}
	}

	lists := map[string][]string{"realuser-image/aws": {"services/gone:TestState/aws"}}
	if got := lostRows(lists, map[string][]string{"realuser-image/aws": nil}, approved); len(got) != 1 {
		t.Errorf("a CI row of a deleted package: lost = %q, want one row", got)
	}
}
