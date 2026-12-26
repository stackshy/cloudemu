package archguard

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// realUserCalls are the servetest calls that only do their work in a
// real-user step: elsewhere they can skip (real-user-job, heavy, tool-missing,
// short), so a test that makes them runs nowhere unless a runcheck
// step runs it.
func realUserCalls() []string {
	return []string{"Start", "StartExpectExit", "StartDockerCommand", "Run", "Heavy", "SkipOtherLeg", "RequireTool", "ToolUnusable",
		"SkipInShort"}
}

// runcheckRun is what one runcheck step runs: packages (repo-relative
// directories; a trailing /... for a tree), a -run pattern and build tags.
type runcheckRun struct {
	job, step string
	pkgs      []string
	run       *regexp.Regexp // nil: every test
	tags      []string
}

// TestGuardRealUserRowsRunInCI keeps every real-user row running: a test
// that starts serve or the image, runs round-trip cases, or calls a servetest
// function that can skip it (directly or through a helper of its package)
// must be run by a go test step that runcheck checks, with its build tags
// and a -run pattern that selects it. A Start with servetest.InTestJob() runs
// in the Test job and needs no such step. Without this guard such a row
// skips in the Test job and runs nowhere.
func TestGuardRealUserRowsRunInCI(t *testing.T) {
	root := repo(t).root
	wf := readCI(t, filepath.Join(root, ciFile))

	rows, err := realUserRows(root)
	if err != nil {
		t.Fatal(err)
	}

	if len(rows) == 0 {
		t.Fatal("found no real-user rows; the scan is broken")
	}

	for _, p := range uncoveredRows(rows, runcheckRuns(wf)) {
		t.Error(p)
	}
}

// realUserRow is a top-level test that reaches a real-user call.
type realUserRow struct {
	dir, file, test string
	build           constraint.Expr // nil: no build constraint
}

// realUserRows scans every _test.go file of the repository, every module.
func realUserRows(root string) ([]realUserRow, error) {
	byDir := map[string][]string{}

	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		name := d.Name()
		if d.IsDir() {
			if p != root && (name == "testdata" || name == "vendor" || name == "node_modules" ||
				strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}

			return nil
		}

		if strings.HasSuffix(name, "_test.go") {
			rel, _ := filepath.Rel(root, filepath.Dir(p))
			byDir[filepath.ToSlash(rel)] = append(byDir[filepath.ToSlash(rel)], p)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	var out []realUserRow

	for _, dir := range slices.Sorted(maps.Keys(byDir)) {
		rows, err := packageRows(dir, byDir[dir])
		if err != nil {
			return nil, err
		}

		out = append(out, rows...)
	}

	return out, nil
}

// packageRows finds the tests of one directory that reach a real-user call,
// following calls to the functions declared in the directory's test files.
func packageRows(dir string, files []string) ([]realUserRow, error) {
	type fn struct {
		file  string
		build constraint.Expr
		calls []string // names of same-package functions it calls
		hit   bool     // makes a real-user call itself
	}

	fns := map[string]*fn{}
	fset := token.NewFileSet()

	for _, file := range files {
		src, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}

		if !bytes.Contains(src, []byte("servetest")) {
			continue
		}

		f, err := parser.ParseFile(fset, file, src, parser.ParseComments)
		if err != nil {
			return nil, err
		}

		build := buildConstraint(f)
		inServetest := f.Name.Name == "servetest"

		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || fd.Recv != nil {
				continue
			}

			info := &fn{file: file, build: build}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}

				switch fun := call.Fun.(type) {
				case *ast.SelectorExpr:
					if x, ok := fun.X.(*ast.Ident); ok && x.Name == "servetest" && isRealUserCall(fun.Sel.Name, call) {
						info.hit = true
					}
				case *ast.Ident:
					if inServetest && isRealUserCall(fun.Name, call) {
						info.hit = true
					}

					info.calls = append(info.calls, fun.Name)
				}

				return true
			})

			fns[fd.Name.Name] = info
		}
	}

	reaches := map[string]bool{}

	for changed := true; changed; {
		changed = false

		for name, f := range fns {
			if reaches[name] {
				continue
			}

			if f.hit || slices.ContainsFunc(f.calls, func(c string) bool { return reaches[c] }) {
				reaches[name], changed = true, true
			}
		}
	}

	var out []realUserRow

	for _, name := range slices.Sorted(maps.Keys(fns)) {
		if reaches[name] && strings.HasPrefix(name, "Test") && name != "TestMain" {
			out = append(out, realUserRow{dir: dir, file: fns[name].file, test: name, build: fns[name].build})
		}
	}

	return out, nil
}

// isRealUserCall reports a real-user call; a Start or StartExpectExit with
// servetest.InTestJob() among its arguments runs in the Test job.
func isRealUserCall(name string, call *ast.CallExpr) bool {
	if !slices.Contains(realUserCalls(), name) {
		return false
	}

	for _, a := range call.Args {
		if c, ok := a.(*ast.CallExpr); ok {
			switch f := c.Fun.(type) {
			case *ast.SelectorExpr:
				if f.Sel.Name == "InTestJob" {
					return false
				}
			case *ast.Ident:
				if f.Name == "InTestJob" {
					return false
				}
			}
		}
	}

	return true
}

func buildConstraint(f *ast.File) constraint.Expr {
	for _, cg := range f.Comments {
		if cg.Pos() > f.Package {
			break
		}

		for _, c := range cg.List {
			if constraint.IsGoBuild(c.Text) {
				if expr, err := constraint.Parse(c.Text); err == nil {
					return expr
				}
			}
		}
	}

	return nil
}

var runFlag = regexp.MustCompile(`-run[ =](?:'([^']*)'|"([^"]*)"|(\S+))`)

// runcheckRuns returns what every runcheck step of the workflow runs.
func runcheckRuns(wf ciWorkflow) []runcheckRun {
	var out []runcheckRun

	for _, id := range slices.Sorted(maps.Keys(wf.Jobs)) {
		j := wf.Jobs[id]

		for _, st := range j.Steps {
			js, _ := parseJSONStep(j.Name, st)
			if js.kind == "" {
				continue
			}

			out = append(out, parseGoTest(j.Name, st, js.goTest))
		}
	}

	return out
}

// parseGoTest reads the packages, -run pattern and -tags of a go test line.
func parseGoTest(job string, st ciStep, line string) runcheckRun {
	r := runcheckRun{job: job, step: st.Name}

	cmd, _, _ := strings.Cut(line, " | tee ")

	if m := runFlag.FindStringSubmatch(cmd); m != nil {
		pattern := m[1] + m[2] + m[3]
		// Only the top-level part selects tests; the shell expands
		// ${fixture} and \$ before go test sees the pattern.
		top, _, _ := strings.Cut(strings.ReplaceAll(pattern, `\$`, "$"), "/")

		re, err := regexp.Compile(top)
		if err != nil {
			re = regexp.MustCompile(`a^`) // selects nothing, so its rows show as not run
		}

		r.run = re
		cmd = strings.Replace(cmd, m[0], "", 1)
	}

	fields := strings.Fields(cmd)
	for i, f := range fields {
		switch {
		case f == "-tags" && i+1 < len(fields):
			r.tags = strings.Split(fields[i+1], ",")
		case strings.HasPrefix(f, "./") || f == ".":
			r.pkgs = append(r.pkgs, path.Join(st.WorkingDirectory, f))
		}
	}

	return r
}

// uncoveredRows lists the rows no runcheck step runs.
func uncoveredRows(rows []realUserRow, runs []runcheckRun) []string {
	var out []string

	for _, row := range rows {
		if !slices.ContainsFunc(runs, func(r runcheckRun) bool { return r.covers(row) }) {
			out = append(out, fmt.Sprintf("%s: %s makes a real-user call (servetest %s), but no runcheck step of %s runs it "+
				"with its build tags; add its package to a Real-user step, or start serve with servetest.InTestJob()",
				row.file, row.test, strings.Join(realUserCalls(), ", "), ciFile))
		}
	}

	return out
}

func (r runcheckRun) covers(row realUserRow) bool {
	if r.run != nil && !r.run.MatchString(row.test) {
		return false
	}

	if row.build != nil && !row.build.Eval(func(tag string) bool {
		return slices.Contains(r.tags, tag) || tag == "linux" || tag == "unix" || tag == "amd64" || tag == "gc" || strings.HasPrefix(tag, "go1.")
	}) {
		return false
	}

	for _, p := range r.pkgs {
		if tree, ok := strings.CutSuffix(p, "/..."); ok {
			if tree == "." || row.dir == tree || strings.HasPrefix(row.dir, tree+"/") {
				return true
			}
		} else if row.dir == p {
			return true
		}
	}

	return false
}

// TestRealUserRowsRunInCICatches proves the guard: the real tree passes, a
// Start in a package no runcheck step runs is reported, and so is a row
// the -run pattern or the build tags leave out.
func TestRealUserRowsRunInCICatches(t *testing.T) {
	root := repo(t).root
	wf := readCI(t, filepath.Join(root, ciFile))
	runs := runcheckRuns(wf)

	rows, err := realUserRows(root)
	if err != nil {
		t.Fatal(err)
	}

	if p := uncoveredRows(rows, runs); len(p) > 0 {
		t.Fatalf("the real tree fails: %v", p)
	}

	dir := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		return p
	}

	persist := write("persist/proofrealuser_test.go", `package persist

import "testing"

func TestProofRealUser(t *testing.T) { start(t) }

func start(t *testing.T) { servetest.Start(t, servetest.WithLeg(servetest.LegAWS)) }

func TestInTestJob(t *testing.T) { servetest.Start(t, servetest.InTestJob()) }
`)
	kube := write("server/kubernetes/kubectl_extra_test.go", `//go:build kubectl

package kubernetes

import "testing"

func TestKubectlExtra(t *testing.T) { servetest.RequireTool(t, "kubectl") }

func TestOtherCLI(t *testing.T) { servetest.RequireTool(t, "kubectl") }
`)
	otherTag := write("server/kubernetes/othertag_test.go", `//go:build e2etool

package kubernetes

import "testing"

func TestKubectlOtherTag(t *testing.T) { servetest.RequireTool(t, "kubectl") }
`)

	var got []string

	for _, d := range []string{"persist", "server/kubernetes"} {
		var files []string
		for _, f := range []string{persist, kube, otherTag} {
			if filepath.Base(filepath.Dir(f)) == filepath.Base(d) {
				files = append(files, f)
			}
		}

		pkgRows, err := packageRows(d, files)
		if err != nil {
			t.Fatal(err)
		}

		got = append(got, uncoveredRows(pkgRows, runs)...)
	}

	all := strings.Join(got, "\n")

	for _, want := range []string{"TestProofRealUser", "TestOtherCLI", "TestKubectlOtherTag"} {
		if !strings.Contains(all, want) {
			t.Errorf("no problem for %s: %v", want, got)
		}
	}

	for _, ok := range []string{"TestInTestJob", "TestKubectlExtra"} {
		if strings.Contains(all, ok+" ") {
			t.Errorf("%s is reported, but it runs in CI: %v", ok, got)
		}
	}
}
