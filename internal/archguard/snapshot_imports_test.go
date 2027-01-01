package archguard

import (
	"go/ast"
	"go/token"
	"path"
	"strconv"
	"strings"
	"testing"
)

// TestGuardSnapshotImports keeps the snapshot contract at the bottom of the
// import graph: internal/snapshot imports only the standard library and
// internal/memstore, so config can carry the writer Gate and any mock can be
// Snapshottable without a cycle; persist imports no providers/ or server/
// package, so the file format never depends on who wrote the state.
func TestGuardSnapshotImports(t *testing.T) {
	s := repo(t)

	for _, st := range s.ruleSites(t, prodFiles(s.files, []string{"internal/snapshot/", "persist/"}), "import", snapshotImportSites) {
		t.Errorf("%s: %s imports a package it must not", st.pos, st.key)
	}
}

func TestSnapshotImportsFixtures(t *testing.T) {
	checkFixtures(t, "snapimports", snapshotImportSites)
}

// snapshotImportSites returns one site, keyed path:import, per import the
// file's package must not have.
func snapshotImportSites(fset *token.FileSet, rel string, f *ast.File) []site {
	dir := path.Dir(rel)

	var out []site

	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || !forbiddenSnapshotImport(dir, p) {
			continue
		}

		pos := fset.Position(imp.Pos())
		out = append(out, site{key: rel + ":" + p, pos: pos.Filename + ":" + strconv.Itoa(pos.Line)})
	}

	return out
}

func forbiddenSnapshotImport(dir, imp string) bool {
	switch {
	case dir == "internal/snapshot":
		first, _, _ := strings.Cut(imp, "/")

		return strings.Contains(first, ".") && imp != modulePath+"/internal/memstore"
	case dir == "persist" || strings.HasPrefix(dir, "persist/"):
		return under(imp, modulePath+"/providers") || under(imp, modulePath+"/server")
	}

	return false
}

// under reports whether imp is pkg or a package below it.
func under(imp, pkg string) bool {
	return imp == pkg || strings.HasPrefix(imp, pkg+"/")
}
