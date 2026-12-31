package archguard

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
	"testing"
)

// TestGuardNoReadersOfOlderLayouts keeps one snapshot reader, for the layout
// this build writes: no production comment or string says it reads state from
// an older build. A comment that uses a phrase for another reason is reworded.
func TestGuardNoReadersOfOlderLayouts(t *testing.T) {
	s := repo(t)

	for _, rel := range prodFiles(s.files, []string{""}, testSupport()...) {
		b, err := s.read(rel)
		if err != nil {
			t.Fatal(err)
		}

		if !hasOlderLayoutPhrase(string(b)) {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		for _, st := range olderLayoutSites(s.fset, rel, f) {
			t.Errorf("%s: %s speaks of an older layout: a build reads only the format it writes, so delete the reader "+
				"(and bump persist.FormatVersion when the layout changes)", st.pos, st.key)
		}
	}
}

func TestNoReadersOfOlderLayoutsFixtures(t *testing.T) {
	checkFixtures(t, "olderlayout", olderLayoutSites)
}

// olderLayoutPhrases are the narrow phrases of a reader of an older layout.
func olderLayoutPhrases() []string {
	return []string{
		"older snapshot", "written before", "from an older", "older version", "predates",
		"snapshot taken before", "snapshots taken before", "before the field existed",
	}
}

func hasOlderLayoutPhrase(text string) bool {
	text = strings.ToLower(text)

	for _, p := range olderLayoutPhrases() {
		if strings.Contains(text, p) {
			return true
		}
	}

	return false
}

// olderLayoutSites returns a site per comment or string literal with a
// phrase, keyed path:Func, path:Type.Method, path:var, or the path alone
// outside every declaration.
func olderLayoutSites(fset *token.FileSet, rel string, f *ast.File) []site {
	var out []site

	add := func(n ast.Node) {
		p := fset.Position(n.Pos())
		out = append(out, site{key: enclosingKey(rel, f, n.Pos()), pos: p.Filename + ":" + strconv.Itoa(p.Line)})
	}

	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if hasOlderLayoutPhrase(c.Text) {
				add(c)
			}
		}
	}

	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && hasOlderLayoutPhrase(lit.Value) {
			add(lit)
		}

		return true
	})

	return out
}

// enclosingKey is the declKey of the top-level declaration that holds pos,
// with its doc comment, or rel outside every declaration.
func enclosingKey(rel string, f *ast.File, pos token.Pos) string {
	for _, d := range f.Decls {
		start := d.Pos()

		switch x := d.(type) {
		case *ast.FuncDecl:
			if x.Doc != nil {
				start = x.Doc.Pos()
			}
		case *ast.GenDecl:
			if x.Doc != nil {
				start = x.Doc.Pos()
			}
		}

		if pos >= start && pos < d.End() {
			return declKey(rel, d)
		}
	}

	return rel
}
