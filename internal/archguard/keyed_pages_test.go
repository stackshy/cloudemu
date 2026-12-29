package archguard

import (
	"go/ast"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const paginationImport = modulePath + "/internal/pagination"

// TestGuardKeyedPages keeps provider lists off offset pages over a copy of
// the store. A function in providers/** is a site when it reads a whole
// store (an All() or SortedValues() call, or a call of a function of its
// package that makes one and returns a slice or a map) and pages the result
// by offset (pagination.Paginate or PaginateSorted, or a function of its
// package or of services/** that calls one): every page copies and sorts
// every entry, and an offset skips or repeats entries when the store changes
// between pages. A list in key order uses pagination.StorePage (Store
// RangeFrom from the last key of the previous page); a list in another order
// the API defines uses pagination.SortedPage (a page after the position of
// the previous page's last item). A site stops the search, so its callers
// are not sites. There is no debt class: an allow line names a site that
// pages a computed result, not a listing. A handler in server/** calls no offset
// pager at all: it pages with pagination.KeyedPage or SortedPage.
func TestGuardKeyedPages(t *testing.T) {
	s := repo(t)

	pagers := exportedPagers(s.packages(t, prodFiles(s.files, []string{"providers/", "services/"})))

	var sites []site
	for _, p := range s.packages(t, prodFiles(s.files, []string{"providers/"})) {
		sites = append(sites, keyedPageSites(p, pagers)...)
	}

	checkRatchetClasses(t, "keyed_pages", sites, classAllow)

	for _, p := range s.packages(t, prodFiles(s.files, []string{"server/"})) {
		for _, o := range offsetPagerSites(p) {
			t.Errorf("%s: %s pages by offset, an item deleted between two pages makes the next one skip an item; "+
				"use pagination.KeyedPage", o.pos, o.key)
		}
	}
}

func TestKeyedPagesFixtures(t *testing.T) {
	pkgFixtures(t, "keyedpages", func(pkgs []*goPkg) []site {
		pagers := exportedPagers(pkgs)

		var out []site
		for _, p := range pkgs {
			if strings.HasPrefix(p.dir, "server/") {
				out = append(out, offsetPagerSites(p)...)
			} else {
				out = append(out, keyedPageSites(p, pagers)...)
			}
		}

		return out
	})
}

// offsetPagerSites returns the functions of p that name an offset pager.
func offsetPagerSites(p *goPkg) []site {
	var out []site

	for _, name := range slices.Sorted(maps.Keys(p.files)) {
		f := p.files[name]
		pagName := importName(f, paginationImport)

		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}

			found := false

			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if e, ok := n.(ast.Expr); ok {
					sel, ok := isPkgSel(e, pagName)
					found = found || (ok && strings.HasPrefix(sel, "Paginate"))
				}

				return !found
			})

			if found {
				out = append(out, site{key: declKey(name, fn), pos: p.pos(fn.Name)})
			}
		}
	}

	return out
}

// pageRole is what a function does with a whole store: read it, page a
// slice by offset, or both (a site).
type pageRole struct{ reads, pages, site bool }

// pagerKey names an exported function of another package: import path and
// name.
func pagerKey(dir, name string) string { return modulePath + "/" + dir + "." + name }

// exportedPagers returns the exported functions of pkgs that page a slice by
// offset without reading a store themselves. It repeats until no package
// adds one, so a pager that calls another package's pager is found.
func exportedPagers(pkgs []*goPkg) map[string]bool {
	out := map[string]bool{}

	for changed := true; changed; {
		changed = false

		for _, p := range pkgs {
			roles := pageRoles(p, out)

			for name, fn := range p.funcs {
				key := pagerKey(p.dir, name)
				if r := roles[fn]; ast.IsExported(name) && r.pages && !r.site && !out[key] {
					out[key], changed = true, true
				}
			}
		}
	}

	return out
}

func keyedPageSites(p *goPkg, pagers map[string]bool) []site {
	roles := pageRoles(p, pagers)

	var out []site

	for fn, r := range roles {
		if r.site {
			out = append(out, site{key: declKey(p.declFile[fn], fn), pos: p.pos(fn.Name)})
		}
	}

	slices.SortFunc(out, func(a, b site) int { return strings.Compare(a.key+a.pos, b.key+b.pos) })

	return out
}

// pageRoles classifies every function and method of p.
func pageRoles(p *goPkg, pagers map[string]bool) map[*ast.FuncDecl]pageRole {
	c := &pageClassifier{p: p, pagers: pagers, done: map[*ast.FuncDecl]pageRole{}, busy: map[*ast.FuncDecl]bool{}}

	for _, fn := range p.funcs {
		c.role(fn)
	}

	for _, recv := range slices.Sorted(maps.Keys(p.methods)) {
		for _, fn := range p.methods[recv] {
			c.role(fn)
		}
	}

	return c.done
}

type pageClassifier struct {
	p      *goPkg
	pagers map[string]bool
	done   map[*ast.FuncDecl]pageRole
	busy   map[*ast.FuncDecl]bool
}

// role returns what fn does. A callee that is a site passes nothing up, and
// a call cycle is cut where it closes.
func (c *pageClassifier) role(fn *ast.FuncDecl) pageRole {
	if r, ok := c.done[fn]; ok {
		return r
	}

	if c.busy[fn] || fn.Body == nil {
		return pageRole{}
	}

	c.busy[fn] = true
	defer delete(c.busy, fn)

	f := c.p.files[c.p.declFile[fn]]
	pagName := importName(f, paginationImport)
	recv := recvName(fn)

	var r pageRole

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		if isStoreRead(call) {
			r.reads = true
		}

		if name, ok := isPkgSel(call.Fun, pagName); ok && strings.HasPrefix(name, "Paginate") {
			r.pages = true
		}

		if c.callsPager(f, call.Fun) {
			r.pages = true
		}

		if callee := c.localCallee(fn, recv, call.Fun); callee != nil {
			cr := c.role(callee)
			r.reads = r.reads || (cr.reads && returnsCollection(callee))
			r.pages = r.pages || cr.pages
		}

		return true
	})

	if r.reads && r.pages {
		r = pageRole{site: true}
	}

	c.done[fn] = r

	return r
}

// isStoreRead reports a whole-store read: x.All() or x.SortedValues().
func isStoreRead(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)

	return ok && len(call.Args) == 0 && (sel.Sel.Name == "All" || sel.Sel.Name == "SortedValues")
}

// returnsCollection reports whether fn returns a slice or a map: only such a
// helper hands its caller the entries of a store it read. A lookup that
// scans a store and returns one value, a bool or nothing does not.
func returnsCollection(fn *ast.FuncDecl) bool {
	if fn.Type.Results == nil {
		return false
	}

	for _, r := range fn.Type.Results.List {
		switch t := derefType(r.Type).(type) {
		case *ast.ArrayType:
			if t.Len == nil {
				return true
			}
		case *ast.MapType:
			return true
		}
	}

	return false
}

// callsPager reports a call of another package's exported pager.
func (c *pageClassifier) callsPager(f *ast.File, fun ast.Expr) bool {
	sel, ok := genericBase(fun).(*ast.SelectorExpr)
	if !ok {
		return false
	}

	x, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}

	for _, imp := range f.Imports {
		ip, err := strconv.Unquote(imp.Path.Value)
		if err == nil && importName(f, ip) == x.Name && c.pagers[ip+"."+sel.Sel.Name] {
			return true
		}
	}

	return false
}

// localCallee resolves a call of a function of the package, or of a method
// through the receiver of fn.
func (c *pageClassifier) localCallee(fn *ast.FuncDecl, recv string, fun ast.Expr) *ast.FuncDecl {
	switch x := genericBase(fun).(type) {
	case *ast.Ident:
		return c.p.funcs[x.Name]
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		if !ok || recv == "" || id.Name != recv {
			return nil
		}

		return c.p.methods[recvType(fn.Recv.List[0].Type)][x.Sel.Name]
	}

	return nil
}
