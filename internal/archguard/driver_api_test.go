package archguard

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/printer"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	driverAPIGolden = "driver_api.golden"
	driverAPIBreaks = "driver_api_breaks.txt"
)

var errBadBreak = errors.New("bad driver_api_breaks.txt line")

// TestGuardDriverMethodsOnlyGrow keeps the driver contract additive: every
// exported interface of services/*/driver is in testdata/driver_api.golden,
// one method or embedded interface per line with its parameter and result
// types. A golden line that no longer matches the code (a method removed,
// renamed or changed) fails unless testdata/driver_api_breaks.txt lists it
// with the owner decision and the commit that allow the break. A new method
// fails until -update adds it; -update also drops golden lines that a break
// line covers, and never drops any other.
func TestGuardDriverMethodsOnlyGrow(t *testing.T) {
	s := repo(t)

	var current []string

	for _, rel := range prodFiles(s.files, []string{"services/"}) {
		if !driverImport.MatchString(modulePath + "/" + path.Dir(rel)) {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		current = append(current, driverAPILines(s.fset, path.Dir(rel), f)...)
	}

	goldenPath := filepath.Join("testdata", driverAPIGolden)

	golden, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatal(err)
	}

	breaksText, err := os.ReadFile(filepath.Join("testdata", driverAPIBreaks))
	if err != nil {
		t.Fatal(err)
	}

	breaks, err := parseBreaks(string(breaksText))
	if err != nil {
		t.Fatal(err)
	}

	problems, next := compareDriverAPI(splitLines(string(golden)), current, breaks)

	if *updateRatchets && next != string(golden) {
		if err := os.WriteFile(goldenPath, []byte(next), 0o644); err != nil { //nolint:gosec // a tracked text file
			t.Fatal(err)
		}
	}

	for _, p := range problems {
		if *updateRatchets && strings.HasPrefix(p, "new driver method") {
			continue
		}

		t.Error(p)
	}
}

// TestDriverAPICompare proves a removed method fails, a listed break passes
// and is dropped by -update, a new method is added, and a break for a
// method that still exists fails.
func TestDriverAPICompare(t *testing.T) {
	golden := []string{"p.I.A() error", "p.I.B(int) error", "p.I.C() string"}
	current := []string{"p.I.A() error", "p.I.B(int64) error", "p.I.D()"}
	breaks := map[string]string{"p.I.C() string": "OD-0", "p.I.A() error": "OD-0"}

	problems, next := compareDriverAPI(golden, current, breaks)

	want := []string{
		"driver_api_breaks.txt lists p.I.A() error, which is still in the code: remove the line",
		"new driver method p.I.B(int64) error: run go test -run TestGuardDriverMethodsOnlyGrow ./internal/archguard -update",
		"new driver method p.I.D(): run go test -run TestGuardDriverMethodsOnlyGrow ./internal/archguard -update",
		"removed or changed driver method p.I.B(int) error: driver interfaces only grow; a break needs an owner " +
			"decision and a line in testdata/driver_api_breaks.txt",
	}
	if strings.Join(problems, "\n") != strings.Join(want, "\n") {
		t.Fatalf("problems:\n%s\nwant:\n%s", strings.Join(problems, "\n"), strings.Join(want, "\n"))
	}

	if next != "p.I.A() error\np.I.B(int) error\np.I.B(int64) error\np.I.D()\n" {
		t.Fatalf("next golden = %q: -update adds B(int64) and D, drops the listed C and keeps the unlisted B(int)", next)
	}

	if _, err := parseBreaks("# header\np.I.C() string\tOD-2\n"); !errors.Is(err, errBadBreak) {
		t.Fatalf("a break line without its commit: err = %v", err)
	}
}

// compareDriverAPI returns the problems and the golden -update writes.
func compareDriverAPI(golden, current []string, breaks map[string]string) ([]string, string) {
	inCode := map[string]bool{}
	for _, l := range current {
		inCode[l] = true
	}

	inGolden := map[string]bool{}
	for _, l := range golden {
		inGolden[l] = true
	}

	var (
		problems []string
		next     []string
	)

	for _, l := range golden {
		switch _, listed := breaks[l]; {
		case inCode[l]:
			next = append(next, l)
		case listed:
		default:
			next = append(next, l)
			problems = append(problems, "removed or changed driver method "+l+": driver interfaces only grow; a break needs "+
				"an owner decision and a line in testdata/"+driverAPIBreaks)
		}
	}

	for _, l := range current {
		if !inGolden[l] {
			next = append(next, l)
			problems = append(problems, "new driver method "+l+": run go test -run TestGuardDriverMethodsOnlyGrow "+
				"./internal/archguard -update")
		}
	}

	for l := range breaks {
		if inCode[l] {
			problems = append(problems, driverAPIBreaks+" lists "+l+", which is still in the code: remove the line")
		}
	}

	slices.Sort(problems)
	slices.Sort(next)
	next = slices.Compact(next)

	return problems, strings.Join(next, "\n") + "\n"
}

// parseBreaks reads <old signature><TAB><decision><TAB><commit> lines; lines
// starting with # are comments.
func parseBreaks(text string) (map[string]string, error) {
	out := map[string]string{}

	for i, line := range splitLines(text) {
		if strings.HasPrefix(line, "#") {
			continue
		}

		f := strings.Split(line, "\t")
		if len(f) != 3 || f[0] == "" || f[1] == "" || f[2] == "" {
			return nil, fmt.Errorf("%w %d: want <old signature><TAB><decision><TAB><commit>", errBadBreak, i+1)
		}

		out[f[0]] = f[1] + " " + f[2]
	}

	return out, nil
}

func splitLines(text string) []string {
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}

	return strings.Split(text, "\n")
}

// driverAPILines renders each method and embedded interface of the exported
// interfaces of f as <pkg>.<Interface>.<Method>(<param types>) <results> or
// <pkg>.<Interface> embeds <type>.
func driverAPILines(fset *token.FileSet, dir string, f *ast.File) []string {
	var out []string

	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}

		for _, spec := range gd.Specs {
			ts := spec.(*ast.TypeSpec) //nolint:forcetypeassert // a type declaration holds type specs

			it, ok := ts.Type.(*ast.InterfaceType)
			if !ok || !ts.Name.IsExported() {
				continue
			}

			prefix := dir + "." + ts.Name.Name

			for _, m := range it.Methods.List {
				ft, isFunc := m.Type.(*ast.FuncType)
				if !isFunc {
					out = append(out, prefix+" embeds "+render(fset, m.Type))

					continue
				}

				for _, n := range m.Names {
					out = append(out, prefix+"."+n.Name+signature(fset, ft))
				}
			}
		}
	}

	return out
}

// signature renders a method's parameter and result types without names.
func signature(fset *token.FileSet, ft *ast.FuncType) string {
	params := typeList(fset, ft.Params)
	results := typeList(fset, ft.Results)

	sig := "(" + strings.Join(params, ", ") + ")"

	switch len(results) {
	case 0:
		return sig
	case 1:
		return sig + " " + results[0]
	default:
		return sig + " (" + strings.Join(results, ", ") + ")"
	}
}

func typeList(fset *token.FileSet, list *ast.FieldList) []string {
	if list == nil {
		return nil
	}

	var out []string

	for _, f := range list.List {
		n := max(len(f.Names), 1)
		for range n {
			out = append(out, render(fset, f.Type))
		}
	}

	return out
}

func render(fset *token.FileSet, e ast.Expr) string {
	var b bytes.Buffer

	_ = printer.Fprint(&b, fset, e)

	return strings.Join(strings.Fields(b.String()), " ")
}
