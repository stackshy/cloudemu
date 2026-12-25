package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"strconv"
	"strings"
	"testing"
)

const cloneAllowlist = "internal/clonegen/types.txt"

// TestGuardStoredTypesClone keeps every type listed in
// internal/clonegen/types.txt a memstore.Cloner, so a store of it hands each
// writer a private copy: its package declares func (x T) Clone() T, or
// func (x *T) Clone() *T for a line naming *T. go generate writes the method
// into clone_gen.go next to the type.
func TestGuardStoredTypesClone(t *testing.T) {
	s := repo(t)

	b, err := s.read(cloneAllowlist)
	if err != nil {
		t.Fatal(err)
	}

	var bad []string

	for i, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		dot := strings.LastIndex(line, ".")
		if dot < 0 || !strings.HasPrefix(line, modulePath+"/") {
			bad = append(bad, cloneAllowlist+":"+strconv.Itoa(i+1)+": not <import path>.<Type>: "+line)

			continue
		}

		dir := strings.TrimPrefix(line[:dot], modulePath+"/")
		name, pointer := strings.CutPrefix(line[dot+1:], "*")

		var files []string

		for _, rel := range prodFiles(s.files, []string{dir + "/"}) {
			if path.Dir(rel) == dir {
				files = append(files, rel)
			}
		}

		var pkg *goPkg
		if pkgs := s.packages(t, files); len(pkgs) == 1 {
			pkg = pkgs[0]
		}

		if msg := cloneProblem(pkg, name, pointer); msg != "" {
			bad = append(bad, cloneAllowlist+":"+strconv.Itoa(i+1)+": "+line+": "+msg)
		}
	}

	for _, b := range bad {
		t.Error(b)
	}
}

// cloneProblem says why type name of p is not a Cloner of the listed form,
// or returns "".
func cloneProblem(p *goPkg, name string, pointer bool) string {
	if p == nil || p.types[name] == nil {
		return "type not found"
	}

	m := p.methods[name]["Clone"]
	if m == nil {
		return "no Clone method: run go generate ./..."
	}

	want := name
	if pointer {
		want = "*" + name
	}

	_, starRecv := m.Recv.List[0].Type.(*ast.StarExpr)
	res := m.Type.Results

	if starRecv != pointer || m.Type.Params.NumFields() != 0 || res.NumFields() != 1 || typeExpr(res.List[0].Type) != want {
		return "Clone is not func (x " + want + ") Clone() " + want
	}

	return ""
}

func typeExpr(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.StarExpr:
		return "*" + typeExpr(x.X)
	default:
		return "?"
	}
}

// TestStoredTypesCloneFixtures proves cloneProblem accepts both Cloner forms
// and flags a missing method, a wrong receiver and a wrong result.
func TestStoredTypesCloneFixtures(t *testing.T) {
	const src = `package p
type V struct{ m map[string]string }
func (x V) Clone() V { return x }
type P struct{ m map[string]string }
func (x *P) Clone() *P { return x }
type None struct{ m map[string]string }
type WrongRecv struct{ m map[string]string }
func (x WrongRecv) Clone() *WrongRecv { return &x }
type WrongResult struct{ m map[string]string }
func (x *WrongResult) Clone() any { return x }
type Params struct{ m map[string]string }
func (x Params) Clone(deep bool) Params { return x }
`

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "p/p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}

	p := newGoPkg(fset, "p", map[string]*ast.File{"p/p.go": f})

	tests := []struct {
		name    string
		pointer bool
		want    string
	}{
		{"V", false, ""},
		{"P", true, ""},
		{"V", true, "Clone is not func (x *V) Clone() *V"},
		{"P", false, "Clone is not func (x P) Clone() P"},
		{"None", true, "no Clone method"},
		{"Missing", false, "type not found"},
		{"WrongRecv", true, "Clone is not"},
		{"WrongResult", true, "Clone is not"},
		{"Params", false, "Clone is not"},
	}

	for _, tc := range tests {
		got := cloneProblem(p, tc.name, tc.pointer)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("cloneProblem(%s, pointer=%v) = %q, want %q", tc.name, tc.pointer, got, tc.want)
		}
	}
}
