package archguard

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// chainFeatures are the features under features/ that reach driver calls only
// as interceptors: recording, metrics, rate limit, fault injection and chaos.
func chainFeatures() []string { return []string{"chaos", "inject", "metrics", "ratelimit", "recorder"} }

// chainFeatureUsers are the packages that build a chain feature for the serve
// process and hand it to the provider factories, or control it through
// /_cloudemu.
func chainFeatureUsers() []string { return []string{"features/", "server/serverkit/", "server/admin/"} }

// chainPackage runs the interceptor chain and delays requests.
const chainPackage = "features/intercept"

// chainRequestFile starts one chain per request with intercept.WithRequest,
// the only name of chainPackage it uses.
const chainRequestFile = "server/pipeline.go"

// TestGuardFeaturesOnlyThroughChain keeps the chain features interceptors
// (config.WithInterceptors) and nothing else. Outside features/, only
// server/serverkit and server/admin import one, so no handler, gate or
// provider applies it a second time or runs its own fault check; and no chain
// feature imports a services/ or providers/ package, so none wraps a driver by
// hand and covers only the methods someone listed. In server/, only serverkit
// imports the chain itself, and server/pipeline.go for intercept.WithRequest.
func TestGuardFeaturesOnlyThroughChain(t *testing.T) {
	s := repo(t)

	files := prodFiles(s.files, []string{""}, testSupport()...)

	for _, st := range s.ruleSites(t, files, modulePath, featureChainSites) {
		t.Errorf("%s: %s; pass the feature to the provider with config.WithInterceptors", st.pos, st.key)
	}
}

func TestFeaturesOnlyThroughChainFixtures(t *testing.T) {
	checkFixtures(t, "features_chain", featureChainSites)
}

// featureChainSites returns a site, keyed "path:import <pkg>", per import of a
// chain feature outside its users and per import of a service or provider
// package in a chain feature.
func featureChainSites(fset *token.FileSet, rel string, f *ast.File) []site {
	inFeature := slices.ContainsFunc(chainFeatures(), func(name string) bool {
		return strings.HasPrefix(rel, "features/"+name+"/")
	})
	user := hasAnyPrefix(rel, chainFeatureUsers())

	var out []site

	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}

		pkg, ok := strings.CutPrefix(p, modulePath+"/")
		if !ok {
			continue
		}

		wraps := inFeature && hasAnyPrefix(pkg, []string{"services/", "providers/"})
		runsChain := pkg == chainPackage && strings.HasPrefix(rel, "server/") && !user && !onlyWithRequest(rel, f)
		if !wraps && !runsChain && (user || !isChainFeature(pkg)) {
			continue
		}

		at := fset.Position(imp.Pos())
		out = append(out, site{key: rel + ":import " + pkg, pos: at.Filename + ":" + strconv.Itoa(at.Line)})
	}

	return out
}

// onlyWithRequest reports whether f is chainRequestFile, imports chainPackage
// under its own name and uses nothing of it but WithRequest.
func onlyWithRequest(rel string, f *ast.File) bool {
	if rel != chainRequestFile {
		return false
	}

	only := !slices.ContainsFunc(f.Imports, func(imp *ast.ImportSpec) bool {
		return imp.Path.Value == strconv.Quote(modulePath+"/"+chainPackage) && imp.Name != nil
	})

	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "intercept" && sel.Sel.Name != "WithRequest" {
				only = false
			}
		}

		return true
	})

	return only
}

// isChainFeature reports whether pkg is a chain feature or a package under it.
func isChainFeature(pkg string) bool {
	feature, ok := strings.CutPrefix(pkg, "features/")
	name, _, _ := strings.Cut(feature, "/")

	return ok && slices.Contains(chainFeatures(), name)
}
