package archguard

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build"
	"go/token"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// skipHelpers is the one place that may skip without a line: servetest's
// marked skips. TestGuardRealUserLegs checks them, runcheck fails a CI step on
// a marker it does not allow, and TestGuardRealUserRowsRunInCI wants each test
// that uses one in a step runcheck checks.
const skipHelpers = "internal/servetest/"

// guardPackage holds the guards that compare with the base branch and skip
// when CLOUDEMU_RATCHET_BASE is unset.
const guardPackage = "internal/archguard/"

// TestGuardNoBareSkips keeps every test of the repository running in CI, the
// contrib modules included. A t.Skip, Skipf or SkipNow call, in a test file or
// a test helper, needs a line in testdata/test_skips.txt with its reason; a
// guard that skips without CLOUDEMU_RATCHET_BASE needs none, but the Ratchets
// job must run it. A file with tests must build in CI: on linux/amd64 with the
// Go release of go.mod, with no tag or with the tags of a runcheck step that
// runs its package. So //go:build ignore, a tag no job sets and a _windows
// file name cannot switch a test off.
func TestGuardNoBareSkips(t *testing.T) {
	t.Parallel()

	s := repo(t)
	wf := readCI(t, filepath.Join(s.root, ciFile))
	files := everyGoFile(t, s)

	sites := s.ruleSites(t, files, ".Skip", bareSkipSites)

	sites, problems := dropBaseSkips(sites, basePackage(t, s), ratchetRuns(wf))
	checkRatchetClasses(t, "test_skips", skipAdvice(sites), classAllow)

	problems = append(problems, checkTestsBuild(t, s, files, runcheckRuns(wf))...)

	for _, p := range problems {
		t.Error(p)
	}
}

// everyGoFile lists the Go files of the root module and of every contrib
// module, relative to the repository root.
func everyGoFile(t *testing.T, s *source) []string {
	t.Helper()

	out := slices.Clone(s.files)

	mods, err := filepath.Glob(filepath.Join(s.root, "contrib", "*", "go.mod"))
	if err != nil || len(mods) == 0 {
		t.Fatalf("no contrib modules: %v", err)
	}

	for _, m := range mods {
		dir := path.Join("contrib", filepath.Base(filepath.Dir(m)))
		if slices.Contains(scannedModules, dir) {
			continue
		}

		files, err := listGoFiles(filepath.Dir(m))
		if err != nil {
			t.Fatal(err)
		}

		for _, f := range files {
			out = append(out, path.Join(dir, f))
		}
	}

	slices.Sort(out)

	return out
}

// bareSkipSites finds the Skip, Skipf and SkipNow calls of a file that imports
// testing, keyed by the function that makes them.
func bareSkipSites(fset *token.FileSet, rel string, f *ast.File) []site {
	if importName(f, "testing") == "" || strings.HasPrefix(rel, skipHelpers) && !strings.HasSuffix(rel, "_test.go") {
		return nil
	}

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return false
		}

		sel, ok := call.Fun.(*ast.SelectorExpr)

		return ok && slices.Contains([]string{"Skip", "Skipf", "SkipNow"}, sel.Sel.Name)
	})
}

// skipAdvice adds to each site what a contributor reads when it is new.
func skipAdvice(sites []site) []site {
	out := slices.Clone(sites)
	for i := range out {
		out[i].pos += ": this skip lets CI pass without running the test. Remove it, or let the test fail when something it needs is missing"
	}

	return out
}

// basePackage is the guard package with its test files.
func basePackage(t *testing.T, s *source) *goPkg {
	t.Helper()

	files := map[string]*ast.File{}

	for _, rel := range s.files {
		if path.Dir(rel)+"/" != guardPackage {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		files[rel] = f
	}

	return newGoPkg(s.fset, path.Clean(guardPackage), files)
}

// ratchetRuns returns the go test commands of the Ratchets job.
func ratchetRuns(wf ciWorkflow) []testRun {
	var out []testRun

	for _, st := range wf.Jobs[jobByName(wf, ratchetJobName)].Steps {
		if st.Env[envRatchetBase] != "" {
			out = append(out, testRuns(st)...)
		}
	}

	return out
}

// dropBaseSkips returns the sites without the skips of p's functions that read
// CLOUDEMU_RATCHET_BASE, and a problem for each test that reaches such a
// skip and that no command of runs selects: it would skip in every job.
func dropBaseSkips(sites []site, p *goPkg, runs []testRun) (kept []site, problems []string) {
	baseSkips := map[string]bool{}

	for _, st := range sites {
		file, name, _ := strings.Cut(st.key, ":")

		fn := p.funcs[name]
		if fn == nil || p.declFile[fn] != file || !mentions(fn, "envRatchetBase") {
			kept = append(kept, st)

			continue
		}

		baseSkips[name] = true
	}

	for _, name := range slices.Sorted(maps.Keys(p.funcs)) {
		if !strings.HasPrefix(name, "Test") || !p.reaches(name, baseSkips, map[string]bool{}) {
			continue
		}

		if !slices.ContainsFunc(runs, func(r testRun) bool {
			re, err := regexp.Compile(topLevel(r.run))

			return err == nil && re.MatchString(name) && slices.Contains(r.pkgs, "./"+p.dir)
		}) {
			problems = append(problems, fmt.Sprintf("%s: %s skips when %s is unset, and the %q job of %s does not run it, so it "+
				"runs nowhere. Add it to the -run pattern of that job", p.declFile[p.funcs[name]], name, envRatchetBase, ratchetJobName, ciFile))
		}
	}

	return kept, problems
}

func mentions(n ast.Node, name string) bool {
	found := false

	ast.Inspect(n, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == name {
			found = true
		}

		return !found
	})

	return found
}

// reaches reports whether the function name is in targets or calls, directly
// or through functions of the package, one that is.
func (p *goPkg) reaches(name string, targets, seen map[string]bool) bool {
	if targets[name] {
		return true
	}

	fn := p.funcs[name]
	if fn == nil || fn.Body == nil || seen[name] {
		return false
	}

	seen[name] = true
	found := false

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && !found {
			if id, ok := call.Fun.(*ast.Ident); ok {
				found = p.reaches(id.Name, targets, seen)
			}
		}

		return !found
	})

	return found
}

// checkTestsBuild wants every file that declares a test to build in CI, with
// no tag or with the tags of a runcheck step that runs one of its tests.
func checkTestsBuild(t *testing.T, s *source, files []string, runs []runcheckRun) []string {
	t.Helper()

	releases, err := goReleases(s)
	if err != nil {
		t.Fatal(err)
	}

	var out []string

	for _, rel := range testFiles(files) {
		src, err := s.read(rel)
		if err != nil {
			t.Fatal(err)
		}

		p, err := testBuildProblem(rel, src, runs, releases)
		if err != nil {
			t.Fatal(err)
		}

		if p != "" {
			out = append(out, p)
		}
	}

	return out
}

// testBuildProblem says why no CI job builds the tests of the file rel, or "".
func testBuildProblem(rel string, src []byte, runs []runcheckRun, releases []string) (string, error) {
	tests := testFunc.FindAllSubmatch(src, -1)
	if len(tests) == 0 {
		return "", nil
	}

	tagSets := [][]string{nil}

	for _, r := range runs {
		if len(r.tags) > 0 && slices.ContainsFunc(tests, func(m [][]byte) bool {
			return r.covers(realUserRow{dir: path.Dir(rel), test: string(m[1])})
		}) {
			tagSets = append(tagSets, r.tags)
		}
	}

	for _, tags := range tagSets {
		ctx := build.Context{GOOS: "linux", GOARCH: "amd64", Compiler: "gc", CgoEnabled: true, BuildTags: tags, ReleaseTags: releases,
			OpenFile: func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(src)), nil }}

		ok, err := ctx.MatchFile(path.Dir(rel), path.Base(rel))
		if err != nil {
			return "", fmt.Errorf("%s: %w", rel, err)
		}

		if ok {
			return "", nil
		}
	}

	return fmt.Sprintf("%s: no CI job builds this test file, so its tests never run: its build constraint or file name needs "+
		"something other than linux/amd64 with Go %s and the -tags of a runcheck step that runs it. Remove the constraint, "+
		"or add a CI step that sets the tag", rel, strings.TrimPrefix(releases[len(releases)-1], "go")), nil
}

var goDirective = regexp.MustCompile(`(?m)^go 1\.(\d+)`)

// goReleases are the release tags (go1.1 and up) of the go line of go.mod, the
// release CI builds with.
func goReleases(s *source) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(s.root, "go.mod"))
	if err != nil {
		return nil, err
	}

	m := goDirective.FindSubmatch(b)
	if m == nil {
		return nil, fmt.Errorf("go.mod: %w: no go line", errBadRatchet)
	}

	minor, err := strconv.Atoi(string(m[1]))
	if err != nil {
		return nil, err
	}

	out := make([]string, 0, minor)
	for i := 1; i <= minor; i++ {
		out = append(out, "go1."+strconv.Itoa(i))
	}

	return out, nil
}

// TestNoBareSkipsCatches proves the skip scan on fixtures, a new skip against
// the list, and the guard skips the Ratchets job must run.
func TestNoBareSkipsCatches(t *testing.T) {
	t.Parallel()

	checkFixtures(t, "test_skips", bareSkipSites)

	problems, _ := compareRatchet("test_skips", nil,
		skipAdvice([]site{{"providers/aws/s3/copy_test.go:TestCopy", "providers/aws/s3/copy_test.go:12"}}))
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "providers/aws/s3/copy_test.go:12: this skip lets CI pass without") {
		t.Errorf("a new skip: problems = %q", problems)
	}

	p := basePackage(t, repo(t))

	var sites []site
	for _, rel := range slices.Sorted(maps.Keys(p.files)) {
		sites = append(sites, bareSkipSites(p.fset, rel, p.files[rel])...)
	}

	runs := ratchetRuns(readCI(t, filepath.Join(repo(t).root, ciFile)))

	if kept, problems := dropBaseSkips(sites, p, runs); len(kept) > 0 || len(problems) > 0 {
		t.Errorf("the real guards: kept %v, problems %v", kept, problems)
	}

	runs[0].run = "^(TestGuardRatchetsOnlyShrink)$"

	if _, problems := dropBaseSkips(sites, p, runs); len(problems) == 0 || !strings.Contains(problems[0], "TestGuardRowFloorsOnlyRise skips when") {
		t.Errorf("a guard the Ratchets job does not run: problems = %v", problems)
	}
}

// TestTestsBuildCatches proves the build check: a file CI builds passes, and
// an ignored one, an unknown tag, a tag of another package's step, another
// system and a newer Go release are reported.
func TestTestsBuildCatches(t *testing.T) {
	t.Parallel()

	releases := []string{"go1.1", "go1.24", "go1.25"}
	runs := []runcheckRun{{pkgs: []string{"server/kubernetes"}, run: regexp.MustCompile("^TestKubectl"), tags: []string{"kubectl"}}}

	const test = "package p\n\nfunc TestKubectlApply(t *testing.T) {}\n"

	for name, tc := range map[string]struct {
		rel, src string
		off      bool
	}{
		"plain":         {"p/a_test.go", test, false},
		"unix":          {"p/a_test.go", "//go:build unix\n\n" + test, false},
		"go-1.25":       {"p/a_test.go", "//go:build go1.25\n\n" + test, false},
		"step-tag":      {"server/kubernetes/a_test.go", "//go:build kubectl\n\n" + test, false},
		"helper-only":   {"p/a_test.go", "//go:build race\n\npackage p\n\nconst raceEnabled = true\n", false},
		"ignore":        {"p/a_test.go", "//go:build ignore\n\n" + test, true},
		"unknown-tag":   {"p/a_test.go", "//go:build nightly\n\n" + test, true},
		"other-package": {"p/a_test.go", "//go:build kubectl\n\n" + test, true},
		"not-selected": {"server/kubernetes/a_test.go",
			"//go:build kubectl\n\npackage p\n\nfunc TestOther(t *testing.T) {}\n", true},
		"windows-name": {"p/a_windows_test.go", test, true},
		"go-1.26":      {"p/a_test.go", "//go:build go1.26\n\n" + test, true},
	} {
		p, err := testBuildProblem(tc.rel, []byte(tc.src), runs, releases)
		if err != nil {
			t.Fatal(err)
		}

		if off := strings.Contains(p, tc.rel+": no CI job builds this test file"); off != tc.off {
			t.Errorf("%s: problem = %q, want reported %v", name, p, tc.off)
		}
	}
}
