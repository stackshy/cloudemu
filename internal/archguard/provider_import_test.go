package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"strconv"
	"strings"
	"testing"
)

// providerImportScope is the handler side of the Server layer: the per-cloud
// trees, the gRPC services and the Kubernetes listener.
func providerImportScope() []string {
	return append(serverCloudScope(), "server/kubernetes/")
}

// TestGuardServerImportsNoProvider keeps handlers on the driver contract: no
// non-test file under server/{aws,azure,gcp,oci,openshift}, server/grpc or
// server/kubernetes imports a providers/** package or type-asserts a value to
// one of its types. A handler calls a services/*/driver interface or a
// portable API wrapper, so the interceptors see every call. The cloud's root
// package may import its own provider package (providers/<cloud>) to read the
// driver set (DriversFrom, the AWS region mux). Ratchet
// testdata/provider_import.txt, keyed "path:import <pkg>" for an import and
// path:Func for a type assertion or a type switch.
func TestGuardServerImportsNoProvider(t *testing.T) {
	s := repo(t)

	checkRatchet(t, "provider_import", s.ruleSites(t, prodFiles(s.files, providerImportScope()), "/providers/",
		providerImportSites))
}

func TestServerImportsNoProviderFixtures(t *testing.T) {
	checkFixtures(t, "provider_import", providerImportSites)
}

// providerImportSites returns each providers/** import of f, except the cloud
// root package's import of its own provider package, and each type assertion
// or type switch with a case of a type of an imported provider package.
func providerImportSites(fset *token.FileSet, rel string, f *ast.File) []site {
	var out []site

	names := map[string]bool{}

	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || !strings.HasPrefix(p, modulePath+"/providers/") {
			continue
		}

		name := p[strings.LastIndex(p, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}

		names[name] = true

		if ownProvider(rel, p) {
			continue
		}

		at := fset.Position(imp.Pos())
		out = append(out, site{key: rel + ":import " + strings.TrimPrefix(p, modulePath+"/"),
			pos: at.Filename + ":" + strconv.Itoa(at.Line)})
	}

	if len(names) == 0 {
		return out
	}

	return append(out, declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		switch n := n.(type) {
		case *ast.TypeAssertExpr:
			return n.Type != nil && providerType(n.Type, names)
		case *ast.TypeSwitchStmt:
			for _, c := range n.Body.List {
				for _, e := range c.(*ast.CaseClause).List {
					if providerType(e, names) {
						return true
					}
				}
			}
		}

		return false
	})...)
}

// ownProvider reports whether rel is in a cloud's root package
// (server/<cloud>/x.go) and p is that cloud's provider package.
func ownProvider(rel, p string) bool {
	dir := path.Dir(rel)

	cloud, ok := strings.CutPrefix(dir, "server/")

	return ok && !strings.Contains(cloud, "/") && p == modulePath+"/providers/"+cloud
}

// providerType reports whether e (a type, maybe a pointer) is a selector on
// one of the provider import names.
func providerType(e ast.Expr, names map[string]bool) bool {
	sel, ok := derefType(e).(*ast.SelectorExpr)
	if !ok {
		return false
	}

	x, ok := sel.X.(*ast.Ident)

	return ok && names[x.Name]
}
