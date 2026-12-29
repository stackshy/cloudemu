package archguard

import (
	"go/ast"
	"go/token"
	"slices"
	"testing"
)

// readsSmallFile are the functions in the scope of
// TestGuardNoWholeSnapshotBuffering that read or build a whole document that is
// not a snapshot, with what it is.
var readsSmallFile = map[string]string{ //nolint:gochecknoglobals // read-only test table
	"persist/body_files.go:readBody":                      "one body chunk",
	"persist/manifest.go:fingerprintOf":                   "the manifest",
	"persist/manifest.go:manifest.write":                  "the manifest",
	"persist/manifest.go:readManifest":                    "the manifest",
	"persist/segment.go:readSegment":                      "one service",
	"server/serverkit/init.go:applyInitFile":              "an init fixture",
	"server/serverkit/endpoints.go:endpointSet.writeFile": "the endpoints file",
}

// TestGuardNoWholeSnapshotBuffering: a snapshot is written and read as a
// stream, so saving or restoring needs no second copy of the state in memory. It
// flags in persist, server/admin, server/serverkit and the snapshot command:
// io.ReadAll of anything but an io.LimitReader, os.ReadFile,
// json.MarshalIndent, a bytes.Buffer in a function that calls WriteBundle, and
// a json.Marshal in a function that names a Capture.
func TestGuardNoWholeSnapshotBuffering(t *testing.T) {
	s := repo(t)
	files := prodFiles(s.files, []string{"persist/", "server/admin/", "server/serverkit/", "cmd/cloudemu/snapshot.go"}, testSupport()...)
	used := map[string]bool{}

	for _, st := range s.ruleSites(t, files, "", bufferingSites) {
		if readsSmallFile[st.key] == "" {
			t.Errorf("%s (%s) holds a whole snapshot in memory: stream it with WriteBundle, ReadBundle or io.Copy, "+
				"or bound what you read with io.LimitReader", st.pos, st.key)
		}

		used[st.key] = true
	}

	for key, what := range readsSmallFile {
		if !used[key] {
			t.Errorf("readsSmallFile lists %s (%s), which has no such call any more: remove it", key, what)
		}
	}
}

func TestSnapshotStreamingFixtures(t *testing.T) {
	checkFixtures(t, "snapshot_streaming", bufferingSites)
}

func bufferingSites(fset *token.FileSet, rel string, f *ast.File) []site {
	ioName, osName := importName(f, "io"), importName(f, "os")
	jsonName, bytesName := importName(f, "encoding/json"), importName(f, "bytes")

	return declSites(fset, rel, f, func(n ast.Node, d ast.Decl) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			name, ok := isPkgSel(sel, bytesName)

			return ok && (name == "Buffer" || name == "NewBuffer") && names(d, "WriteBundle")
		}

		call, ok := n.(*ast.CallExpr)
		if !ok {
			return false
		}

		if name, ok := isPkgSel(call.Fun, ioName); ok {
			return name == "ReadAll" && !limited(call.Args, ioName)
		}

		if name, ok := isPkgSel(call.Fun, osName); ok {
			return name == "ReadFile"
		}

		name, ok := isPkgSel(call.Fun, jsonName)

		return ok && (name == "MarshalIndent" || name == "Marshal" && names(d, "Capture"))
	})
}

// limited reports whether args is one call of io.LimitReader.
func limited(args []ast.Expr, ioName string) bool {
	return slices.ContainsFunc(args, func(a ast.Expr) bool {
		call, ok := a.(*ast.CallExpr)
		if !ok {
			return false
		}

		name, ok := isPkgSel(call.Fun, ioName)

		return ok && name == "LimitReader"
	})
}

// names reports whether d uses the identifier name.
func names(d ast.Decl, name string) bool {
	found := false

	ast.Inspect(d, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == name {
			found = true
		}

		return !found
	})

	return found
}
