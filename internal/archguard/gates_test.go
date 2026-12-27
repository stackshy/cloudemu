package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"regexp"
	"strings"
	"testing"
)

// stageFile matches the files that hold the adapters of a cloud's stages.
var stageFile = regexp.MustCompile(`^server/(aws|azure|gcp|oci|openshift)/(gates|authenticate(_[a-z]+)?|admit|scope|authorize|containers|locks|audit)\.go$`)

// servicePath is a string literal that names the path of one service.
var servicePath = regexp.MustCompile(`^/[A-Za-z0-9._$-]+/?`)

// TestGuardGatesHoldNoServiceKnowledge keeps the stage files of a cloud
// (server/<cloud>/{gates,authenticate*,admit,scope,authorize,containers,
// locks,audit}.go) free of knowledge about one service: they do not compare or
// switch on a route's Service, and hold no path literal and no ARM namespace.
// What a service needs is a field of its Route or a lookup in another file.
func TestGuardGatesHoldNoServiceKnowledge(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"server/"})

	seen := 0

	for _, f := range files {
		if stageFile.MatchString(f) {
			seen++
		}
	}

	if seen == 0 {
		t.Fatal("no stage file found: name the files that hold the stages now")
	}

	for _, st := range s.ruleSites(t, files, "", serviceKnowledgeSites) {
		t.Errorf("%s: %s names one service in a stage file: put it on the Route of the service", st.pos, st.key)
	}
}

func TestGatesHoldNoServiceKnowledgeFixtures(t *testing.T) {
	checkFixtures(t, "gate_service", serviceKnowledgeSites)
}

func serviceKnowledgeSites(fset *token.FileSet, rel string, f *ast.File) []site {
	if !stageFile.MatchString(path.Clean(rel)) {
		return nil
	}

	return declSites(fset, rel, f, func(n ast.Node, _ ast.Decl) bool {
		switch x := n.(type) {
		case *ast.BinaryExpr:
			return (x.Op == token.EQL || x.Op == token.NEQ) && (isServiceField(x.X) || isServiceField(x.Y))
		case *ast.SwitchStmt:
			return isServiceField(x.Tag)
		case *ast.BasicLit:
			lit, ok := stringLit(x)
			return ok && (servicePath.MatchString(lit) || strings.HasPrefix(strings.ToLower(lit), "microsoft."))
		default:
			return false
		}
	})
}

// isServiceField reports whether e reads a field named Service.
func isServiceField(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)

	return ok && sel.Sel.Name == "Service"
}
