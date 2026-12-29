package archguard

import (
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"testing"
)

// TestGuardTopologyHasNoCloudRules keeps the rules of the clouds out of the
// connectivity engine: no production file of features/topology names a security
// rule, an ACL rule or a driver symbol of one cloud. The engine asks the
// provider for its packet rules (driver.PacketRules) and matches those.
func TestGuardTopologyHasNoCloudRules(t *testing.T) {
	s := repo(t)

	for _, v := range s.ruleSites(t, prodFiles(s.files, []string{"features/topology/"}), "", cloudRuleSites) {
		t.Errorf("%s: %s: the provider turns its rules into driver.PacketRules", v.pos, v.key)
	}
}

func TestTopologyHasNoCloudRulesFixtures(t *testing.T) {
	checkFixtures(t, "cloudrules", cloudRuleSites)
}

func cloudRuleSites(fset *token.FileSet, rel string, f *ast.File) []site {
	cloudRule := regexp.MustCompile(`^(SecurityRule|NetworkACLRule|IngressRules|EgressRules|(AWS|Azure|GCP|OCI)[A-Z]\w*)$`)

	var out []site

	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && cloudRule.MatchString(sel.Sel.Name) {
			p := fset.Position(sel.Pos())
			out = append(out, site{key: rel + ":" + sel.Sel.Name, pos: p.Filename + ":" + strconv.Itoa(p.Line)})
		}

		return true
	})

	return out
}
