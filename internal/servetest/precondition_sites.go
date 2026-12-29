package servetest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const modulePath = "github.com/stackshy/cloudemu/v2/"

// PreconditionSites describes where one cloud builds the FailedPrecondition
// and Aborted errors its APIs answer.
type PreconditionSites struct {
	Header string   // explains the golden to whoever classifies a new site
	Module string   // the module root, relative to the test
	Roots  []string // the cloud's providers and handlers
	Codec  string   // the cloud's codec package, such as server/wire/gcprest

	// OwnTable reports whether a source file of a handler package gives these
	// errors an answer of its own.
	OwnTable func(src string) bool
	// Answer is what the shared table answers err.
	Answer func(err error) string
}

// CheckPreconditionSites compares the sites with the golden file at path, so a
// new one is classified before it reaches a client. With update it rewrites
// the file instead.
func CheckPreconditionSites(tb testing.TB, golden string, update bool, sites *PreconditionSites) {
	tb.Helper()

	scan := siteScan{PreconditionSites: sites, seen: map[string]bool{}, reasons: map[string]string{}, tables: map[string]string{}}
	for _, root := range sites.Roots {
		scan.tree(tb, root)
	}

	got := sites.Header + strings.Join(scan.lines(), "")

	if update {
		if err := os.WriteFile(golden, []byte(got), errorGoldenFileMode); err != nil {
			tb.Fatal(err)
		}

		return
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		tb.Fatal(err)
	}

	if diff := siteDiff(string(want), got); diff != "" {
		tb.Errorf("the FailedPrecondition and Aborted sites changed; classify them as %s says:\n%s", golden, diff)
	}
}

// siteScan walks the cloud's packages and the shared packages they import.
type siteScan struct {
	*PreconditionSites

	seen    map[string]bool
	reasons map[string]string // string constants, by name
	tables  map[string]string // handler packages with an answer of their own, by service
	sites   []site
}

type site struct {
	pkg, fn, code, reason, message string
}

func (s *siteScan) tree(tb testing.TB, root string) {
	tb.Helper()

	err := filepath.WalkDir(filepath.Join(s.Module, root), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || d.Name() == "testdata" {
			return err
		}

		rel, err := filepath.Rel(s.Module, p)
		if err != nil {
			return err
		}

		return s.pkg(filepath.ToSlash(rel))
	})
	if err != nil {
		tb.Fatal(err)
	}
}

// pkg reads one package and the services, internal and codec packages it imports.
func (s *siteScan) pkg(rel string) error {
	if s.seen[rel] {
		return nil
	}

	s.seen[rel] = true

	files, err := filepath.Glob(filepath.Join(s.Module, rel, "*.go"))
	if err != nil {
		return err
	}

	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}

		src, err := os.ReadFile(name) //nolint:gosec // G304: a source file of this module
		if err != nil {
			return err
		}

		if rel != s.Codec && s.OwnTable(string(src)) {
			s.tables[path.Base(rel)] = rel
		}

		file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}

		s.file(rel, file)

		if err := s.imports(file); err != nil {
			return err
		}
	}

	return nil
}

func (s *siteScan) imports(file *ast.File) error {
	for _, imp := range file.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return err
		}

		rel, ok := strings.CutPrefix(p, modulePath)
		if !ok || !strings.HasPrefix(rel, "services/") && !strings.HasPrefix(rel, "internal/") && rel != s.Codec {
			continue
		}

		if err := s.pkg(rel); err != nil {
			return err
		}
	}

	return nil
}

func (s *siteScan) file(rel string, file *ast.File) {
	for _, decl := range file.Decls {
		fn := "var"
		if d, ok := decl.(*ast.FuncDecl); ok {
			fn = d.Name.Name
		}

		ast.Inspect(decl, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				s.constants(n)
			case *ast.CallExpr:
				if st, ok := siteOf(n); ok {
					st.pkg, st.fn = rel, fn
					s.sites = append(s.sites, st)
				}
			}

			return true
		})
	}
}

func (s *siteScan) constants(spec *ast.ValueSpec) {
	for i, name := range spec.Names {
		if i < len(spec.Values) {
			if v, ok := literal(spec.Values[i]); ok {
				s.reasons[name.Name] = v
			}
		}
	}
}

// siteOf reads a call such as cerrors.NewReasonf(cerrors.Aborted, reason, format, ...).
func siteOf(call *ast.CallExpr) (site, bool) {
	fun, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !slices.Contains([]string{"New", "Newf", "NewReason", "NewReasonf"}, fun.Sel.Name) || len(call.Args) == 0 {
		return site{}, false
	}

	code := nameOf(call.Args[0])
	if code != cerrors.FailedPrecondition.String() && code != cerrors.Aborted.String() {
		return site{}, false
	}

	st, args := site{code: code}, call.Args[1:]
	if strings.HasPrefix(fun.Sel.Name, "NewReason") {
		if v, ok := literal(args[0]); ok {
			st.reason = v
		} else {
			st.reason = "$" + nameOf(args[0])
		}

		args = args[1:]
	}

	st.message = messageOf(args[0])

	return st, true
}

// messageOf is the literal text of a message, with ... for a computed part.
func messageOf(e ast.Expr) string {
	if v, ok := literal(e); ok {
		return v
	}

	if b, ok := e.(*ast.BinaryExpr); ok {
		return messageOf(b.X) + messageOf(b.Y)
	}

	return "..."
}

func literal(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}

	v, err := strconv.Unquote(lit.Value)

	return v, err == nil
}

func nameOf(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.SelectorExpr:
		return e.Sel.Name
	case *ast.Ident:
		return e.Name
	default:
		return ""
	}
}

func (s *siteScan) lines() []string {
	out := make([]string, 0, len(s.sites))

	for _, st := range s.sites {
		if name, ok := strings.CutPrefix(st.reason, "$"); ok {
			st.reason = s.reasons[name]
			if st.reason == "" {
				st.reason = "(" + name + ")"
			}
		}

		out = append(out, fmt.Sprintf("%s %s | %s | %s | %s | %s\n", st.pkg, st.fn, st.code, st.reason, s.answer(&st), st.message))
	}

	slices.Sort(out)

	return out
}

// answer is what the shared table answers, or the service whose own table does.
func (s *siteScan) answer(st *site) string {
	if rel, ok := s.tables[path.Base(st.pkg)]; ok {
		return "table of " + rel
	}

	code, _ := cerrors.ParseCode(st.code)

	return s.Answer(cerrors.NewReason(code, st.reason, ""))
}

// siteDiff lists the lines only one side has: one new site moves all lines
// after it, so a comparison by line number says nothing.
func siteDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")

	var b strings.Builder

	for _, l := range w {
		if !slices.Contains(g, l) {
			b.WriteString("- " + l + "\n")
		}
	}

	for _, l := range g {
		if !slices.Contains(w, l) {
			b.WriteString("+ " + l + "\n")
		}
	}

	if b.Len() == 0 && want != got {
		return "the same lines in another order or number\n"
	}

	return b.String()
}
