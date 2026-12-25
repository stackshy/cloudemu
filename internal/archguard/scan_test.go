package archguard

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// scannedModules are the modules besides the root module whose files the
// guards read. The other contrib modules are separate builds with their own
// rules.
var scannedModules = []string{"contrib/terraform"}

// source is the list of Go files of the root module and contrib/terraform,
// walked once per test binary. Files are read and parsed on first use and
// kept, so every guard shares one parse.
type source struct {
	root  string
	fset  *token.FileSet
	files []string // repo-relative, slash-separated, sorted

	mu     sync.Mutex
	parsed map[string]*ast.File
	text   map[string][]byte
}

var (
	repoOnce sync.Once
	repoSrc  *source
	repoErr  error
)

// repo returns the walked source tree.
func repo(t *testing.T) *source {
	t.Helper()

	repoOnce.Do(func() {
		root, err := servetest.RepoRoot()
		if err != nil {
			repoErr = err

			return
		}

		files, err := listGoFiles(root)
		repoSrc = &source{root: root, fset: token.NewFileSet(), files: files,
			parsed: map[string]*ast.File{}, text: map[string][]byte{}}
		repoErr = err
	})

	if repoErr != nil {
		t.Fatal(repoErr)
	}

	return repoSrc
}

// listGoFiles walks the root module and the scanned modules. It skips
// testdata, vendor, hidden and underscore directories, and nested modules
// that are not scanned.
func listGoFiles(root string) ([]string, error) {
	var out []string

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel := filepath.ToSlash(strings.TrimPrefix(strings.TrimPrefix(path, root), string(filepath.Separator)))

		if d.IsDir() {
			if rel == "" {
				return nil
			}

			if skipDir(path, rel, d.Name()) {
				return filepath.SkipDir
			}

			return nil
		}

		if strings.HasSuffix(rel, ".go") {
			out = append(out, rel)
		}

		return nil
	})

	sort.Strings(out)

	return out, err
}

func skipDir(path, rel, name string) bool {
	switch {
	case name == "testdata" || name == "vendor" || name == "node_modules":
		return true
	case strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_"):
		return true
	}

	if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
		for _, m := range scannedModules {
			if rel == m {
				return false
			}
		}

		return true
	}

	return false
}

// read returns the source of rel.
func (s *source) read(rel string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if b, ok := s.text[rel]; ok {
		return b, nil
	}

	b, err := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}

	s.text[rel] = b

	return b, nil
}

// parse returns the AST of rel, with comments.
func (s *source) parse(rel string) (*ast.File, error) {
	b, err := s.read(rel)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if f, ok := s.parsed[rel]; ok {
		return f, nil
	}

	f, err := parser.ParseFile(s.fset, rel, b, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	s.parsed[rel] = f

	return f, nil
}

// filesWith returns the parsed files among rels whose source contains needle.
// The byte search keeps the guards from parsing files they cannot match.
func (s *source) filesWith(t *testing.T, rels []string, needle string) map[string]*ast.File {
	t.Helper()

	out := map[string]*ast.File{}

	for _, rel := range rels {
		b, err := s.read(rel)
		if err != nil {
			t.Fatal(err)
		}

		if !bytes.Contains(b, []byte(needle)) {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		out[rel] = f
	}

	return out
}

// testFiles returns the _test.go files of rels outside the excluded prefixes.
func testFiles(rels []string, excluded ...string) []string {
	var out []string

	for _, rel := range rels {
		if strings.HasSuffix(rel, "_test.go") && !hasAnyPrefix(rel, excluded) {
			out = append(out, rel)
		}
	}

	return out
}

// goFiles returns rels outside the excluded prefixes.
func goFiles(rels []string, excluded ...string) []string {
	var out []string

	for _, rel := range rels {
		if !hasAnyPrefix(rel, excluded) {
			out = append(out, rel)
		}
	}

	return out
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}

	return false
}

// importName returns the name f uses for the import path, or "" when f does
// not import it.
func importName(f *ast.File, path string) string {
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != path {
			continue
		}

		if imp.Name != nil {
			return imp.Name.Name
		}

		return path[strings.LastIndex(path, "/")+1:]
	}

	return ""
}

// stringLit returns the value of a string literal expression.
func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}

	v, err := strconv.Unquote(lit.Value)

	return v, err == nil
}

// position renders a node as path:line.
func (s *source) position(n ast.Node) string {
	p := s.fset.Position(n.Pos())

	return p.Filename + ":" + strconv.Itoa(p.Line)
}
