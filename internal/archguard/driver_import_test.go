package archguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// serverCloudScope are the per-cloud handler trees and the gRPC services.
func serverCloudScope() []string {
	return []string{"server/aws/", "server/azure/", "server/gcp/", "server/oci/", "server/openshift/", "server/grpc/"}
}

var driverOrProvider = regexp.MustCompile(`^github\.com/stackshy/cloudemu/v2/(services/[^/]+/driver|providers/.+)$`)

// TestGuardServerImportsDriver keeps the Server layer a translator: every
// handler package reaches its state through a services/*/driver interface or
// a provider, so a package that imports neither holds rules or data of its
// own. Shared codec helpers are allow lines.
func TestGuardServerImportsDriver(t *testing.T) {
	s := repo(t)

	files := map[string]*ast.File{}

	for _, rel := range prodFiles(s.files, serverCloudScope()) {
		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		files[rel] = f
	}

	checkRatchet(t, "driver_import", driverImportSites(files))
}

// driverImportSites returns one site per package directory where no file
// imports a driver or provider package. files is keyed by repo path.
func driverImportSites(files map[string]*ast.File) []site {
	imports := map[string]bool{}
	dirs := map[string]bool{}

	for rel, f := range files {
		dir := path.Dir(rel)
		dirs[dir] = true

		for _, imp := range f.Imports {
			if p, err := strconv.Unquote(imp.Path.Value); err == nil && driverOrProvider.MatchString(p) {
				imports[dir] = true
			}
		}
	}

	var out []site

	for _, dir := range slices.Sorted(func(yield func(string) bool) {
		for d := range dirs {
			if !yield(d) {
				return
			}
		}
	}) {
		if !imports[dir] {
			out = append(out, site{key: dir, pos: dir})
		}
	}

	return out
}

// TestServerImportsDriverFixtures checks the package fixtures: a package with
// no driver or provider import is flagged, one with either is not.
func TestServerImportsDriverFixtures(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("testdata", "src", "driver_import", "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no driver_import fixtures: %v", err)
	}

	files := map[string]*ast.File{}

	for _, p := range paths {
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}

		first, _, _ := strings.Cut(string(src), "\n")

		f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}

		files[strings.TrimSpace(strings.TrimPrefix(first, fixturePath))] = f
	}

	got := driverImportSites(files)
	if len(got) != 1 || got[0].key != "server/aws/nodriver" {
		t.Fatalf("flagged %v, want only server/aws/nodriver", got)
	}
}
