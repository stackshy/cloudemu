package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"strconv"
	"strings"
	"testing"
)

// serverPackage is the import path of the Server layer.
const serverPackage = modulePath + "/server"

// TestGuardNoImportOfServer keeps the layers one way: the Server layer calls
// drivers and providers, never the reverse. No non-test file under providers/
// or services/ imports server or a package under it. Ratchet
// testdata/server_import.txt, keyed "<package dir> -> <server package>".
func TestGuardNoImportOfServer(t *testing.T) {
	s := repo(t)

	checkRatchet(t, "server_import", s.ruleSites(t, prodFiles(s.files, []string{"providers/", "services/"}), `"`+serverPackage, serverImportSites))
}

func TestNoImportOfServerFixtures(t *testing.T) {
	checkFixtures(t, "server_import", serverImportSites)
}

// serverImportSites returns one site per import of a server package, keyed by
// the importing package directory and the imported package.
func serverImportSites(fset *token.FileSet, rel string, f *ast.File) []site {
	var out []site

	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || (p != serverPackage && !strings.HasPrefix(p, serverPackage+"/")) {
			continue
		}

		pos := fset.Position(imp.Pos())
		out = append(out, site{
			key: path.Dir(rel) + " -> " + strings.TrimPrefix(p, modulePath+"/"),
			pos: pos.Filename + ":" + strconv.Itoa(pos.Line),
		})
	}

	return out
}
