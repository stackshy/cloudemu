package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"strconv"
	"strings"
	"testing"
)

const serverModule = "github.com/stackshy/cloudemu/v2/server/"

// driversClouds are the server packages whose Drivers carry the provider clock.
func driversClouds() []string { return []string{"aws", "azure", "gcp", "oci"} }

// TestGuardDriversFromSetsClock keeps the provider's clock on the wire server:
// every DriversFrom in server/{aws,azure,gcp,oci} returns a Drivers literal
// that sets Clock, and server/serverkit builds no Drivers literal of its own,
// so serve always goes through DriversFrom. Strict, no ratchet.
func TestGuardDriversFromSetsClock(t *testing.T) {
	s := repo(t)

	var sites []site

	for _, cloud := range driversClouds() {
		files := s.filesWith(t, prodFiles(s.files, []string{"server/" + cloud + "/"}), "func DriversFrom(")
		found := false

		for rel, f := range files {
			if path.Dir(rel) != "server/"+cloud {
				continue
			}

			found = found || driversFromDecl(f) != nil
			sites = append(sites, driversClockSites(s.fset, rel, f)...)
		}

		if !found {
			t.Errorf("server/%s has no DriversFrom", cloud)
		}
	}

	for rel, f := range s.filesWith(t, prodFiles(s.files, []string{"server/serverkit/"}), "Drivers{") {
		sites = append(sites, driversClockSites(s.fset, rel, f)...)
	}

	for _, st := range sites {
		t.Errorf("%s: %s", st.pos, st.key)
	}
}

func TestDriversFromSetsClockFixtures(t *testing.T) {
	checkFixtures(t, "drivers_clock", driversClockSites)
}

// driversClockSites returns, in a server/<cloud> package, each DriversFrom
// return that is not a Drivers literal setting Clock, and in server/serverkit
// each Drivers literal of a cloud server package.
func driversClockSites(fset *token.FileSet, rel string, f *ast.File) []site {
	at := func(n ast.Node, key string) site {
		p := fset.Position(n.Pos())

		return site{key: key, pos: p.Filename + ":" + strconv.Itoa(p.Line)}
	}

	var out []site

	if strings.HasPrefix(rel, "server/serverkit/") {
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.CompositeLit); ok && isCloudDrivers(f, lit.Type) {
				out = append(out, at(lit, "serverkit builds a Drivers literal; use DriversFrom"))
			}

			return true
		})

		return out
	}

	fn := driversFromDecl(f)
	if fn == nil || fn.Body == nil {
		return nil
	}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		ret, ok := n.(*ast.ReturnStmt)
		if !ok {
			return true
		}

		if len(ret.Results) != 1 || !setsClock(ret.Results[0]) {
			out = append(out, at(ret, "DriversFrom returns Drivers without Clock"))
		}

		return true
	})

	return out
}

// driversFromDecl returns the package function DriversFrom of f, or nil.
func driversFromDecl(f *ast.File) *ast.FuncDecl {
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "DriversFrom" {
			return fn
		}
	}

	return nil
}

// setsClock reports whether e is a Drivers{...} literal with a Clock key.
func setsClock(e ast.Expr) bool {
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		return false
	}

	if id, ok := lit.Type.(*ast.Ident); !ok || id.Name != "Drivers" {
		return false
	}

	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Clock" {
				return true
			}
		}
	}

	return false
}

// isCloudDrivers reports whether typ is <pkg>.Drivers for a cloud server
// package imported by f.
func isCloudDrivers(f *ast.File, typ ast.Expr) bool {
	for _, cloud := range driversClouds() {
		name := importName(f, serverModule+cloud)
		if name == "" {
			continue
		}

		if sel, ok := isPkgSel(typ, name); ok && sel == "Drivers" {
			return true
		}
	}

	return false
}
