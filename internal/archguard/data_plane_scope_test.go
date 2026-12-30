package archguard

import (
	"go/ast"
	"go/token"
	"slices"
	"testing"
)

// azurearmImport holds the storage host parsers, which the storage kind and
// the routes share.
const azurearmImport = modulePath + "/server/wire/azurearm"

// dataPlaneKindsFile is the one place that reads the parent resource of a
// data-plane request from its host.
const dataPlaneKindsFile = "server/azure/data_plane_scope.go"

// TestGuardDataPlaneHostResolution keeps handlers from finding the parent of a
// data-plane call (the vault, namespace, cluster or workspace) by themselves.
// A declaration under server/azure that reads the Host of an *http.Request is a
// site, except when it hands the host to a storage host parser of
// server/wire/azurearm. A route declares DataPlane and its handler reads
// scope.Request.DataPlane instead. Debt lines are today's host parsers; an
// allow line names a function that writes the host into a URL or checks it for
// something other than a parent.
func TestGuardDataPlaneHostResolution(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"server/azure/"}, dataPlaneKindsFile)

	checkRatchet(t, "data_plane_hosts", s.ruleSites(t, files, ".Host", requestHostSites))
}

func TestDataPlaneHostResolutionFixtures(t *testing.T) {
	checkFixtures(t, "dataplanehosts", requestHostSites)
}

// requestHostSites returns one site per read of the Host field of an
// *http.Request parameter.
func requestHostSites(fset *token.FileSet, rel string, f *ast.File) []site {
	httpName, armName := importName(f, "net/http"), importName(f, azurearmImport)

	var out []site

	for _, d := range f.Decls {
		requests := requestParams(d, httpName)
		skip := map[ast.Node]bool{}

		ast.Inspect(d, func(n ast.Node) bool {
			for _, e := range hostExempt(n, armName) {
				skip[e] = true
			}

			return true
		})

		out = append(out, declSites(fset, rel, &ast.File{Decls: []ast.Decl{d}}, func(n ast.Node, _ ast.Decl) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Host" || skip[n] {
				return false
			}

			x, ok := sel.X.(*ast.Ident)

			return ok && requests[x.Name]
		})...)
	}

	return out
}

// requestParams returns the names of the *http.Request parameters of d and of
// the function literals in it.
func requestParams(d ast.Decl, httpName string) map[string]bool {
	names := map[string]bool{}

	ast.Inspect(d, func(n ast.Node) bool {
		ft, ok := n.(*ast.FuncType)
		if !ok {
			return true
		}

		for _, p := range ft.Params.List {
			star, ok := p.Type.(*ast.StarExpr)
			if !ok {
				continue
			}

			if name, ok := isPkgSel(star.X, httpName); !ok || name != "Request" {
				continue
			}

			for _, id := range p.Names {
				names[id.Name] = true
			}
		}

		return true
	})

	return names
}

// hostExempt returns the expressions under n that may read a request's host:
// the arguments of a storage host parser, and the target of an assignment.
func hostExempt(n ast.Node, armName string) []ast.Expr {
	switch x := n.(type) {
	case *ast.CallExpr:
		name, ok := isPkgSel(x.Fun, armName)
		if ok && slices.Contains([]string{"StorageHost", "IsStorageHost", "IsServiceHost"}, name) {
			return x.Args
		}
	case *ast.AssignStmt:
		return x.Lhs
	}

	return nil
}
