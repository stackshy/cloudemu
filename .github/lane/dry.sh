set -e
R=$PWD; mkdir -p /tmp/tm; cat > /tmp/tm/main.go <<"GOEOF"
// typemove moves named types, constants, errors and pure helpers of a provider
// package into a driver package and rewrites every user.
//
// usage: typemove [-n] [-seed A,B] [-stay A,B] <repo> <provider pkg dir> <driver pkg dir>
//
// The seeds are the names the non-test files under server/ select from the
// provider package, plus -seed. Types a moved declaration needs move with it,
// with their methods and const groups.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const mod = "github.com/stackshy/cloudemu/v2"

type edit struct {
	pos, end int
	text     string
}

type unit struct { // one movable declaration
	objs  []types.Object
	node  ast.Node // GenDecl, Spec or FuncDecl
	decl  ast.Decl
	file  *ast.File
	recv  types.Object // for methods
	whole bool         // node covers its whole decl
}

func must(err error) {
	if err != nil {
		fmt.Println("ERROR", err)
		os.Exit(1)
	}
}

func export(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func main() {
	dry := flag.Bool("n", false, "report only")
	seedF := flag.String("seed", "", "")
	stayF := flag.String("stay", "", "names that must not move")
	renF := flag.String("rename", "", "old=New,...")
	flag.Parse()

	root, prov, drv := flag.Arg(0), flag.Arg(1), flag.Arg(2)
	provPath := mod + "/" + prov
	drvPath := mod + "/" + drv

	stay := map[string]bool{"Mock": true, "API": true, "New": true, "NewAPI": true}
	for _, s := range strings.Split(*stayF, ",") {
		stay[s] = true
	}

	rename := map[string]string{}
	for _, s := range strings.Split(*renF, ",") {
		if o, n, ok := strings.Cut(s, "="); ok {
			rename[o] = n
		}
	}

	users := findUsers(root, provPath)
	seeds := map[string]bool{}

	for _, s := range strings.Split(*seedF, ",") {
		if s != "" {
			seeds[s] = true
		}
	}

	for _, u := range users {
		if strings.HasPrefix(u.rel, "server/") && !strings.HasSuffix(u.rel, "_test.go") {
			for _, sel := range u.sels {
				if !stay[sel.Sel.Name] {
					seeds[sel.Sel.Name] = true
				}
			}
		}
	}

	p := load(filepath.Join(root, prov), provPath)
	info, fset, scope := p.TypesInfo, p.Fset, p.Types.Scope()
	unitOf := map[types.Object]*unit{}
	methods := map[types.Object][]*unit{}

	for _, f := range p.Syntax {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				o := info.Defs[d.Name]
				u := &unit{objs: []types.Object{o}, node: d, decl: d, file: f, whole: true}
				if d.Recv != nil {
					t := d.Recv.List[0].Type
					if s, ok := t.(*ast.StarExpr); ok {
						t = s.X
					}
					if ix, ok := t.(*ast.IndexExpr); ok {
						t = ix.X
					}
					u.recv = info.Uses[t.(*ast.Ident)]
					methods[u.recv] = append(methods[u.recv], u)
				} else {
					unitOf[o] = u
				}
			case *ast.GenDecl:
				if d.Tok == token.IMPORT {
					continue
				}

				iota_ := false
				ast.Inspect(d, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok && id.Name == "iota" {
						iota_ = true
					}
					return true
				})

				add := func(s ast.Spec, u *unit) {
					switch s := s.(type) {
					case *ast.TypeSpec:
						u.objs = append(u.objs, info.Defs[s.Name])
					case *ast.ValueSpec:
						for _, n := range s.Names {
							u.objs = append(u.objs, info.Defs[n])
						}
					}
				}

				if iota_ || len(d.Specs) == 1 {
					u := &unit{node: d, decl: d, file: f, whole: true}
					for _, s := range d.Specs {
						add(s, u)
					}
					for _, o := range u.objs {
						unitOf[o] = u
					}

					continue
				}

				for _, s := range d.Specs {
					u := &unit{node: s, decl: d, file: f}
					add(s, u)
					for _, o := range u.objs {
						unitOf[o] = u
					}
				}
			}
		}
	}

	moved := map[*unit]bool{}
	movedObj := map[types.Object]bool{}

	var need func(u *unit, why string)
	need = func(u *unit, why string) {
		if u == nil || moved[u] {
			return
		}

		for _, o := range u.objs {
			if stay[o.Name()] {
				fmt.Printf("STAY %s needed by %s\n", o.Name(), why)
				return
			}
		}

		if strings.HasSuffix(fset.Position(u.node.Pos()).Filename, "_test.go") {
			fmt.Println("TESTDECL", u.objs[0].Name(), why)
			return
		}

		moved[u] = true

		for _, o := range u.objs {
			if u.recv == nil {
				movedObj[o] = true
			}
			fmt.Printf("move %-30s %-12s (%s)\n", o.Name(), filepath.Base(fset.Position(u.node.Pos()).Filename), why)
		}

		ast.Inspect(u.node, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				if o := info.Uses[id]; o != nil && o.Parent() == scope {
					need(unitOf[o], u.objs[0].Name())
				}
			}
			return true
		})

		for _, o := range u.objs {
			for _, m := range methods[o] {
				if filepath.Base(fset.Position(m.node.Pos()).Filename) == "clone_gen.go" {
					fmt.Println("CLONEGEN", o.Name())
				}

				need(m, "method of "+o.Name())
			}
		}
	}

	var names []string
	for s := range seeds {
		names = append(names, s)
	}
	sort.Strings(names)

	for _, s := range names {
		o := scope.Lookup(s)
		if o == nil {
			fmt.Println("NOSEED", s)
			continue
		}
		need(unitOf[o], "seed")
	}

	// constants declared with a moved type
	for _, n := range scope.Names() {
		o := scope.Lookup(n)
		if c, ok := o.(*types.Const); ok {
			if nt, ok := c.Type().(*types.Named); ok && movedObj[nt.Obj()] {
				need(unitOf[o], "const of "+nt.Obj().Name())
			}
		}
	}

	inMoved := func(pos token.Pos) bool {
		for u := range moved {
			if u.node.Pos() <= pos && pos < u.node.End() {
				return true
			}
		}
		return false
	}

	// unexported names the provider still uses
	stillUsed := map[types.Object][]string{}
	for id, o := range info.Uses {
		if o.Pkg() != p.Types || o.Exported() || inMoved(id.Pos()) {
			continue
		}

		if movedObj[o] || declaredInMoved(o, moved) {
			stillUsed[o] = append(stillUsed[o], filepath.Base(fset.Position(id.Pos()).String()))
		}
	}

	for o, at := range stillUsed {
		if rename[o.Name()] == "" {
			rename[o.Name()] = export(o.Name())
		}
		fmt.Printf("EXPORT %s -> %s (%s) used at %d places: %v\n", o.Name(), rename[o.Name()], o.String(), len(at), at[:min(3, len(at))])
	}

	if *dry {
		return
	}

	newName := func(o types.Object) string {
		if _, ok := stillUsed[o]; ok || movedObj[o] || declaredInMoved(o, moved) {
			if n := rename[o.Name()]; n != "" && !o.Exported() {
				return n
			}
		}
		return o.Name()
	}

	drvFiles := map[string]*bytes.Buffer{} // base -> decls
	drvImports := map[string]map[string]string{}
	edits := map[string][]edit{}

	for _, f := range p.Syntax {
		name := fset.Position(f.Pos()).Filename
		tf := fset.File(f.Pos())
		src, err := os.ReadFile(name)
		must(err)
		off := func(p token.Pos) int { return tf.Offset(p) }

		var idents []edit
		movedRanges := []edit{}

		for _, d := range f.Decls {
			var us []*unit
			for u := range moved {
				if u.decl == d {
					us = append(us, u)
				}
			}
			if len(us) == 0 {
				continue
			}

			sort.Slice(us, func(i, j int) bool { return us[i].node.Pos() < us[j].node.Pos() })

			g, isGen := d.(*ast.GenDecl)
			all := us[0].whole || (isGen && len(us) == len(g.Specs))

			if all {
				start := d.Pos()
				if doc := docOf(d); doc != nil {
					start = doc.Pos()
				}
				movedRanges = append(movedRanges, edit{off(start), lineEnd(src, off(d.End())), ""})
			} else {
				for _, u := range us {
					start := u.node.Pos()
					if doc := docOf(u.node); doc != nil {
						start = doc.Pos()
					}
					s := lineStart(src, off(start))
					movedRanges = append(movedRanges, edit{s, lineEnd(src, off(u.node.End())), "(" + g.Tok.String()})
				}
			}
		}

		contains := func(o int) bool {
			for _, r := range movedRanges {
				if r.pos <= o && o < r.end {
					return true
				}
			}
			return false
		}

		ast.Inspect(f, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}

			o := info.Uses[id]
			if o == nil {
				o = info.Defs[id]
			}
			if o == nil || o.Pkg() != p.Types {
				return true
			}

			nn := newName(o)
			at := off(id.Pos())

			if movedObj[o] && !contains(at) {
				nn = "driver." + nn
			}
			if nn != id.Name {
				t := nn
				idents = append(idents, edit{at, at + len(id.Name), t})
			}
			return true
		})

		base := filepath.Base(name)
		if base == filepath.Base(prov)+".go" {
			base = "driver.go"
		}

		for _, r := range movedRanges {
			var in []edit
			for _, e := range idents {
				if r.pos <= e.pos && e.pos < r.end {
					in = append(in, edit{e.pos - r.pos, e.end - r.pos, e.text})
				}
			}
			text := apply(src[r.pos:r.end], in)
			if tok, ok := strings.CutPrefix(r.text, "("); ok {
				text = tok + " (\n" + text + "\n)"
			}
			if drvFiles[base] == nil {
				drvFiles[base] = &bytes.Buffer{}
				drvImports[base] = map[string]string{}
			}
			fmt.Fprintf(drvFiles[base], "%s\n\n", strings.TrimRight(text, "\n"))
			for _, im := range f.Imports {
				q, _ := strconv.Unquote(im.Path.Value)
				drvImports[base][importName(im, q)] = importText(im)
			}
		}

		var out []edit
		for _, e := range idents {
			if !contains(e.pos) {
				out = append(out, e)
			}
		}
		for _, r := range movedRanges {
			end := r.end
			for end < len(src) && src[end] == '\n' && r.pos > 0 {
				end++
			}
			out = append(out, edit{r.pos, end, ""})
		}
		if len(out) > 0 {
			edits[name] = out
		}
	}

	for name, es := range edits {
		src, err := os.ReadFile(name)
		must(err)
		must(os.WriteFile(name, fixImports(name, []byte(apply(src, es)), drvPath, "driver"), 0o644))
		fmt.Println("wrote", name)
	}

	must(os.MkdirAll(filepath.Join(root, drv), 0o755))
	for base, b := range drvFiles {
		name := filepath.Join(root, drv, base)
		if _, err := os.Stat(name); err == nil {
			name = filepath.Join(root, drv, "NEW_"+base)
		}
		var h bytes.Buffer
		h.WriteString("package driver\n\nimport (\n")
		var ks []string
		for k := range drvImports[base] {
			ks = append(ks, k)
		}
		sort.Slice(ks, func(i, j int) bool { return drvImports[base][ks[i]] < drvImports[base][ks[j]] })
		for _, std := range []bool{true, false} {
			for _, k := range ks {
				t := drvImports[base][k]
				if (!strings.Contains(t, ".")) == std {
					h.WriteString("\t" + t + "\n")
				}
			}
			h.WriteString("\n")
		}
		h.WriteString(")\n\n")
		h.Write(b.Bytes())
		must(os.WriteFile(name, fixImports(name, h.Bytes(), "", ""), 0o644))
		fmt.Println("wrote", name)
	}

	// importers
	movedNames := map[string]string{}
	for o := range movedObj {
		movedNames[o.Name()] = newName(o)
	}

	for _, u := range users {
		if len(u.sels) == 0 {
			continue
		}
		src, err := os.ReadFile(filepath.Join(root, u.rel))
		must(err)

		alias := "driver"
		if u.hasDriver {
			alias = filepath.Base(prov) + "driver"
		}
		if u.drvAlias[drvPath] != "" {
			alias = u.drvAlias[drvPath]
		}

		var es []edit
		for _, s := range u.sels {
			if nn, ok := movedNames[s.Sel.Name]; ok {
				a, b := u.fset.Position(s.Pos()).Offset, u.fset.Position(s.End()).Offset
				es = append(es, edit{a, b, alias + "." + nn})
			}
		}
		if len(es) == 0 {
			continue
		}
		name := filepath.Join(root, u.rel)
		must(os.WriteFile(name, fixImports(name, []byte(apply(src, es)), drvPath, alias), 0o644))
		fmt.Println("user ", u.rel)
	}
}

// declaredInMoved reports a field or method of a moved type.
func declaredInMoved(o types.Object, moved map[*unit]bool) bool {
	if o.Pos() == token.NoPos {
		return false
	}
	isField := false
	if v, ok := o.(*types.Var); ok {
		isField = v.IsField()
	}
	fn, isFn := o.(*types.Func)
	isMethod := isFn && fn.Type().(*types.Signature).Recv() != nil
	if !isField && !isMethod {
		return false
	}
	for u := range moved {
		if u.node.Pos() <= o.Pos() && o.Pos() < u.node.End() {
			if isMethod && u.recv == nil {
				continue
			}
			return true
		}
	}
	return false
}

func docOf(n ast.Node) *ast.CommentGroup {
	switch n := n.(type) {
	case *ast.FuncDecl:
		return n.Doc
	case *ast.GenDecl:
		return n.Doc
	case *ast.TypeSpec:
		return n.Doc
	case *ast.ValueSpec:
		return n.Doc
	}
	return nil
}

func lineEnd(src []byte, o int) int {
	for o < len(src) && src[o] != '\n' {
		o++
	}
	if o < len(src) {
		o++
	}
	return o
}

func lineStart(src []byte, o int) int {
	for o > 0 && src[o-1] != '\n' {
		o--
	}
	return o
}

func apply(src []byte, es []edit) string {
	sort.SliceStable(es, func(i, j int) bool { return es[i].pos < es[j].pos })
	var b strings.Builder
	at := 0
	for _, e := range es {
		if e.pos < at {
			continue
		}
		b.Write(src[at:e.pos])
		b.WriteString(e.text)
		at = e.end
	}
	b.Write(src[at:])
	return b.String()
}

func importName(im *ast.ImportSpec, p string) string {
	if im.Name != nil {
		return im.Name.Name
	}
	return guessName(p)
}

func guessName(p string) string {
	base := p[strings.LastIndex(p, "/")+1:]
	if p == mod+"/errors" {
		return "errors"
	}
	return base
}

func importText(im *ast.ImportSpec) string {
	if im.Name != nil {
		return im.Name.Name + " " + im.Path.Value
	}
	return im.Path.Value
}

// fixImports drops the imports the file no longer uses, adds the driver
// import when it is used, and formats.
func fixImports(name string, src []byte, add, alias string) []byte {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		fmt.Println("PARSE", name, err)
		return src
	}
	used := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := s.X.(*ast.Ident); ok {
				used[id.Name] = true
			}
		}
		return true
	})

	var es []edit
	var decl *ast.GenDecl
	have := false
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
			decl = g
		}
	}

	type imp struct{ path, text string }
	var local []imp
	kept := 0
	last := -1

	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		n := importName(im, p)
		off := fset.Position(im.Pos()).Offset
		end := fset.Position(im.End()).Offset
		if p == add {
			have = true
		}
		// a module local package whose name differs from its last element keeps its import
		if n != "_" && n != "." && !used[n] && (strings.HasPrefix(p, mod) || !strings.Contains(p, ".")) {
			es = append(es, edit{lineStart(src, off), lineEnd(src, end), ""})
			continue
		}
		kept++
		if strings.HasPrefix(p, mod) {
			local = append(local, imp{p, ""})
			last = off
		}
	}
	_ = local

	if add != "" && !have && used[alias] {
		line := "\t"
		if alias != add[strings.LastIndex(add, "/")+1:] {
			line += alias + " "
		}
		line += strconv.Quote(add) + "\n"
		switch {
		case decl == nil:
			at := lineEnd(src, fset.Position(f.Name.End()).Offset)
			es = append(es, edit{at, at, "\nimport " + strings.TrimSpace(line) + "\n"})
		case !decl.Lparen.IsValid():
			a, b := fset.Position(decl.Pos()).Offset, fset.Position(decl.End()).Offset
			im := f.Imports[0]
			if kept == 0 {
				es = []edit{{a, b, "import " + strings.TrimSpace(line)}}
			} else {
				sep := "\n"
				if strings.HasPrefix(im.Path.Value, "\""+mod) {
					sep = ""
				}
				es = []edit{{a, b, "import (\n\t" + importText(im) + "\n" + sep + line + ")"}}
			}
		case last >= 0:
			at := lineStart(src, last)
			es = append(es, edit{at, at, line})
		default:
			at := fset.Position(decl.Rparen).Offset
			es = append(es, edit{at, at, "\n" + line})
		}
	} else if decl != nil && kept == 0 {
		es = []edit{{fset.Position(decl.Pos()).Offset, lineEnd(src, fset.Position(decl.End()).Offset), ""}}
	}

	out := apply(src, es)
	b, err := format.Source([]byte(out))
	if err != nil {
		fmt.Println("FORMAT", name, err)
		return []byte(out)
	}
	return sortLocal(b)
}

// sortLocal collapses blank runs in the import block and lets gofmt sort it.
func sortLocal(b []byte) []byte {
	s := string(b)
	i := strings.Index(s, "import (\n")
	if i < 0 {
		return b
	}
	j := i + strings.Index(s[i:], "\n)")
	block := s[i:j]
	for strings.Contains(block, "\n\n\n") {
		block = strings.ReplaceAll(block, "\n\n\n", "\n\n")
	}
	block = strings.Replace(block, "import (\n\n", "import (\n", 1)
	block = strings.TrimRight(block, "\n")
	out, err := format.Source([]byte(s[:i] + block + s[j:]))
	if err != nil {
		return b
	}
	return out
}

type user struct {
	rel       string
	fset      *token.FileSet
	sels      []*ast.SelectorExpr
	hasDriver bool // the name driver is taken
	drvAlias  map[string]string
}

func findUsers(root, provPath string) []*user {
	var out []*user
	for _, d := range []string{"server", "providers", "services", "cmd", "persist", "features", "internal", "contrib", "examples", "seed", "."} {
		must(filepath.WalkDir(filepath.Join(root, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if e.IsDir() {
				if d == "." && p != filepath.Join(root, d) {
					return filepath.SkipDir
				}
				if e.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") {
				return nil
			}
			src, err := os.ReadFile(p)
			must(err)
			if !bytes.Contains(src, []byte(`"`+provPath+`"`)) {
				return nil
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, p, src, parser.ParseComments)
			must(err)
			rel, _ := filepath.Rel(root, p)
			u := &user{rel: rel, fset: fset, drvAlias: map[string]string{}}
			name := ""
			for _, im := range f.Imports {
				q, _ := strconv.Unquote(im.Path.Value)
				n := importName(im, q)
				if q == provPath {
					name = n
				}
				if strings.HasSuffix(q, "/driver") {
					u.drvAlias[q] = n
				}
				if n == "driver" {
					u.hasDriver = true
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if s, ok := n.(*ast.SelectorExpr); ok {
					if id, ok := s.X.(*ast.Ident); ok && id.Name == name {
						u.sels = append(u.sels, s)
					}
				}
				return true
			})
			out = append(out, u)
			return nil
		}))
	}
	return out
}

type loaded struct {
	Syntax    []*ast.File
	TypesInfo *types.Info
	Fset      *token.FileSet
	Types     *types.Package
}

// fakeImporter hands out empty packages: only names of the package itself
// have to resolve, so nothing is compiled.
type fakeImporter map[string]*types.Package

func (m fakeImporter) Import(p string) (*types.Package, error) {
	if m[p] == nil {
		m[p] = types.NewPackage(p, guessName(p))
		m[p].MarkComplete()
	}
	return m[p], nil
}

func load(dir, path string) *loaded {
	l := &loaded{Fset: token.NewFileSet(), TypesInfo: &types.Info{Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{}, Types: map[ast.Expr]types.TypeAndValue{}}}
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	must(err)
	base := ""
	for _, pass := range []bool{false, true} {
		for _, n := range names {
			if strings.HasSuffix(n, "_test.go") != pass {
				continue
			}
			f, err := parser.ParseFile(l.Fset, n, nil, parser.ParseComments)
			must(err)
			if !pass {
				base = f.Name.Name
			}
			if f.Name.Name == base {
				l.Syntax = append(l.Syntax, f)
			}
		}
	}
	cfg := types.Config{Importer: fakeImporter{}, Error: func(error) {}, FakeImportC: true}
	l.Types, _ = cfg.Check(path, l.Fset, l.Syntax, l.TypesInfo)
	return l
}
GOEOF
printf "module typemove

go 1.25.0
" > /tmp/tm/go.mod; (cd /tmp/tm && go vet . && go build -o /tmp/typemove .)
for s in aks apimanagement appconfiguration aro batch chaosstudio communication containerapps; do echo "=== $s"; /tmp/typemove -n $R providers/azure/$s services/$s/driver; done
echo "=== cosmos"; /tmp/typemove -n -stay Meta,NewMeta $R providers/azure/cosmosdb services/database/driver
