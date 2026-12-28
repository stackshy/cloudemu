package gcprest

import (
	"bytes"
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

const (
	moduleRoot = "../../.."
	modulePath = "github.com/stackshy/cloudemu/v2"
	sitesFile  = "testdata/failed_precondition_sites.golden"
)

// sitesHeader explains the golden to whoever has to classify a new site.
const sitesHeader = `# Every place that builds a FailedPrecondition or Aborted error a Google API can answer.
# package function | code | reason | answer | message
#
# A stale etag is Aborted (409). A failed precondition is a 400 unless its reason
# has another documented status. Check a new line against the API reference, then
# rewrite the file with: go test ./server/wire/gcprest -run TestFailedPreconditionSitesGolden -update
`

// TestFailedPreconditionSitesGolden lists every FailedPrecondition and Aborted
// error of the packages behind the Google APIs with the answer it gets, so a
// new one is classified before it reaches a client.
func TestFailedPreconditionSitesGolden(t *testing.T) {
	scan := siteScan{seen: map[string]bool{}, reasons: map[string]string{}}
	for _, root := range []string{"providers/gcp", "server/gcp"} {
		scan.tree(t, root)
	}

	got := sitesHeader + strings.Join(scan.lines(), "")

	if *updateErrorsGolden {
		if err := os.WriteFile(sitesFile, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}

		return
	}

	want, err := os.ReadFile(sitesFile)
	if err != nil {
		t.Fatal(err)
	}

	if diff := lineDiff(string(want), got); diff != "" {
		t.Errorf("the FailedPrecondition and Aborted sites changed; classify them as %s says:\n%s", sitesFile, diff)
	}
}

// siteScan walks the Google packages and the shared packages they import.
type siteScan struct {
	seen    map[string]bool
	reasons map[string]string // string constants, by name
	sites   []site
	tables  []string // services whose handler gives reasons an answer of their own
}

type site struct {
	pkg, fn, code, reason, message string
}

func (s *siteScan) tree(t *testing.T, root string) {
	t.Helper()

	err := filepath.WalkDir(filepath.Join(moduleRoot, root), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || d.Name() == "testdata" {
			return err
		}

		rel, err := filepath.Rel(moduleRoot, p)
		if err != nil {
			return err
		}

		return s.pkg(filepath.ToSlash(rel))
	})
	if err != nil {
		t.Fatal(err)
	}
}

// pkg reads one package and the services, internal and gcprest packages it imports.
func (s *siteScan) pkg(rel string) error {
	if s.seen[rel] {
		return nil
	}

	s.seen[rel] = true

	files, err := filepath.Glob(filepath.Join(moduleRoot, rel, "*.go"))
	if err != nil {
		return err
	}

	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}

		src, err := os.ReadFile(name)
		if err != nil {
			return err
		}

		if bytes.Contains(src, []byte("wire.Table[gcprest.Entry]")) && bytes.Contains(src, []byte("Reasons:")) {
			s.tables = append(s.tables, path.Base(rel))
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

		rel, ok := strings.CutPrefix(p, modulePath+"/")
		if !ok || !strings.HasPrefix(rel, "services/") && !strings.HasPrefix(rel, "internal/") && rel != "server/wire/gcprest" {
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
	if svc := path.Base(st.pkg); slices.Contains(s.tables, svc) {
		return "table of server/gcp/" + svc
	}

	code, _ := cerrors.ParseCode(st.code)
	e := Errors().Resolve(cerrors.NewReason(code, st.reason, ""))

	return fmt.Sprintf("%d %s", e.HTTP, e.Reason)
}

func lineDiff(want, got string) string {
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
