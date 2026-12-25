package archguard

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
	"testing"
)

// TestGuardProvidersSpeakNoHTTP keeps HTTP in the Server layer: no non-test
// file under providers/ or services/ imports net/http (or a package under
// it). Product HTTP data planes are allow lines.
func TestGuardProvidersSpeakNoHTTP(t *testing.T) {
	s := repo(t)

	checkRatchet(t, "provider_http", s.ruleSites(t, prodFiles(s.files, []string{"providers/", "services/"}), `"net/http`, httpImportSites))
}

func TestProvidersSpeakNoHTTPFixtures(t *testing.T) {
	checkFixtures(t, "provider_http", httpImportSites)
}

// httpImportSites returns one site, keyed by the file, per net/http import.
func httpImportSites(fset *token.FileSet, rel string, f *ast.File) []site {
	var out []site

	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || (p != "net/http" && !strings.HasPrefix(p, "net/http/")) {
			continue
		}

		pos := fset.Position(imp.Pos())
		out = append(out, site{key: rel, pos: pos.Filename + ":" + strconv.Itoa(pos.Line)})
	}

	return out
}
