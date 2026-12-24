package azure_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// failClosedReason marks packages whose handlers already reject every child
// path they do not route (404, 405 or 501), confirmed by the e6810314 probes.
const failClosedReason = "rejects unrouted child paths already"

// childPathNoChildren lists the ParsePath packages that have no row in
// childPathRows, each with the reason. Known limit: the scan works per
// package, so a new resource type added to a package that already has a row
// is not caught here; the reviewer checks that the row table gained it.
func childPathNoChildren() map[string]string {
	noChildren := map[string]string{}

	for _, pkg := range []string{
		"apimanagement", "appconfiguration", "applicationgateway", "bastion", "batch", "cache",
		"communication", "containerinstances", "cosmosaccount", "cosmosdb", "databricks", "datafactory",
		"disks", "elasticsan", "firewall", "frontdoor", "healthcareapis", "iothub", "logic", "managedlustre",
		"mongocluster", "notificationhubs", "purview", "redisenterprise", "signalr", "streamanalytics",
		"virtualmachines", "webpubsub",
	} {
		noChildren[pkg] = failClosedReason
	}

	noChildren["iam"] = "only reads the scope of a role assignment, it serves no resource type of its own"

	return noChildren
}

const azurearmImportPath = "github.com/stackshy/cloudemu/v2/server/wire/azurearm"

// parsePathPackages returns the server/azure subpackages whose non-test files
// call azurearm.ParsePath. The walk covers nested packages (attributed to their
// top-level directory) and the call is recognised under whatever name the file
// imports the package by: an alias, or a dot import.
func parsePathPackages(t *testing.T) []string {
	t.Helper()

	seen := map[string]bool{}
	fset := token.NewFileSet()

	err := filepath.WalkDir(".", func(f string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		pkg, _, nested := strings.Cut(filepath.ToSlash(f), "/")
		if d.IsDir() || !nested || !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") || seen[pkg] {
			return nil
		}

		file, perr := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		if perr != nil {
			t.Fatalf("parse %s: %v", f, perr)
		}

		if callsParsePath(file) {
			seen[pkg] = true
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	out := make([]string, 0, len(seen))
	for pkg := range seen {
		out = append(out, pkg)
	}

	sort.Strings(out)

	return out
}

// callsParsePath reports whether file refers to azurearm.ParsePath, resolving
// the local name the file gives the azurearm import.
func callsParsePath(file *ast.File) bool {
	local, dot := "", false

	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, `"`) != azurearmImportPath {
			continue
		}

		switch {
		case imp.Name == nil:
			local = "azurearm"
		case imp.Name.Name == ".":
			dot = true
		default:
			local = imp.Name.Name
		}
	}

	found := false

	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok && local != "" && id.Name == local && x.Sel.Name == "ParsePath" {
				found = true
			}
		case *ast.Ident:
			if dot && x.Name == "ParsePath" {
				found = true
			}
		}

		return !found
	})

	return found
}

// TestChildPathRowsCoverEveryParsePathPackage is the drift guard: a new
// handler package that parses ARM paths must get a child-path row (and so a
// guard) or a stated reason it needs none.
func TestChildPathRowsCoverEveryParsePathPackage(t *testing.T) {
	rows := map[string]bool{}
	for _, row := range childPathRows() {
		rows[row.pkg] = true
	}

	noChildren := childPathNoChildren()
	scanned := parsePathPackages(t)

	if len(scanned) == 0 {
		t.Fatal("scan found no package calling azurearm.ParsePath")
	}

	for _, pkg := range scanned {
		if !rows[pkg] && noChildren[pkg] == "" {
			t.Errorf("package %s calls azurearm.ParsePath but has no child-path row", pkg)
		}
	}

	found := map[string]bool{}
	for _, pkg := range scanned {
		found[pkg] = true
	}

	for pkg := range rows {
		if !found[pkg] {
			t.Errorf("child-path row for %s, which no longer calls azurearm.ParsePath", pkg)
		}
	}

	for pkg := range noChildren {
		if !found[pkg] {
			t.Errorf("childPathNoChildren lists %s, which no longer calls azurearm.ParsePath", pkg)
		}
	}
}

// TestCallsParsePathSeesAliasesAndDotImports pins that the scan is not fooled by
// importing azurearm under another name.
func TestCallsParsePathSeesAliasesAndDotImports(t *testing.T) {
	const imp = `"` + azurearmImportPath + `"`

	tests := []struct {
		name, src string
		want      bool
	}{
		{"plain", `package p; import ` + imp + `; var _ = azurearm.ParsePath`, true},
		{"alias", `package p; import arm ` + imp + `; var _ = arm.ParsePath`, true},
		{"dot import", `package p; import . ` + imp + `; var _ = ParsePath`, true},
		{"other package named azurearm", `package p; import azurearm "example.com/other"; var _ = azurearm.ParsePath`, false},
		{"no call", `package p; import ` + imp + `; var _ = azurearm.WriteJSON`, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "x.go", tt.src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}

			if got := callsParsePath(file); got != tt.want {
				t.Errorf("callsParsePath = %v, want %v", got, tt.want)
			}
		})
	}
}
