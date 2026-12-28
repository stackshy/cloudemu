package driverscan

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// apiType is the generated type that embeds a package's Mock.
const apiType = "API"

// NoContextMethods returns the exported Mock methods of dir that belong to a
// driver interface and do not take a context first, sorted by name. The
// interfaces are those of the driver packages dir imports; root is the module
// root those imports resolve under.
func NoContextMethods(root, dir string) ([]Method, error) {
	methods, err := MockMethodsWithSignatures(dir)
	if err != nil {
		return nil, err
	}

	ops, err := importedOperations(root, dir)
	if err != nil {
		return nil, err
	}

	var out []Method

	for _, m := range methods {
		if !m.CtxFirst && ops[m.Name] {
			out = append(out, m)
		}
	}

	return out, nil
}

// OperationsOutsideDriver returns the methods of dir the chain wraps that no
// interface of the driver packages dir imports declares, sorted by name. root
// is the module root those imports resolve under.
func OperationsOutsideDriver(root, dir string) ([]Method, error) {
	methods, err := InterceptableMethods(dir)
	if err != nil {
		return nil, err
	}

	ops, err := importedOperations(root, dir)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(methods, func(m Method) bool { return ops[m.Name] }), nil
}

// importedOperations returns the names of the operations in every interface
// of the driver packages dir imports.
func importedOperations(root, dir string) (map[string]bool, error) {
	paths, err := driverImports(dir)
	if err != nil {
		return nil, err
	}

	out := map[string]bool{}

	for path := range paths {
		ifaces, err := ParseInterfaces(moduleDir(root, path))
		if errors.Is(err, fs.ErrNotExist) {
			continue // a fixture copied out of the module; in the module it would not compile
		}

		if err != nil {
			return nil, err
		}

		for _, i := range ifaces {
			for _, op := range i.Operations {
				out[op.Name] = true
			}
		}
	}

	return out, nil
}

// driverImports returns the import paths of the driver packages of this
// module that dir imports.
func driverImports(dir string) (map[string]bool, error) {
	files, err := ParseDir(token.NewFileSet(), dir, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}

	out := map[string]bool{}

	for _, f := range files {
		for _, path := range ImportAliases(f) {
			if strings.HasPrefix(path, ModulePath+"/") && strings.HasSuffix(path, "/driver") {
				out[path] = true
			}
		}
	}

	return out, nil
}

// MockMarkers returns the //cloudemu:<kind> <arg> lines in the doc comment of
// dir's Mock type. Method is empty.
func MockMarkers(dir string) ([]Marker, error) {
	fset := token.NewFileSet()

	files, err := ParseDir(fset, dir, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	var out []Marker

	for _, file := range files {
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}

			for _, spec := range gd.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.Name == mockType {
					out = append(out, markers(fset, declComments(gd, ts), mockType, "")...)
				}
			}
		}
	}

	return out, nil
}

// markers reads the marker lines of one doc comment.
func markers(fset *token.FileSet, doc *ast.CommentGroup, recv, method string) []Marker {
	if doc == nil {
		return nil
	}

	var out []Marker

	for _, c := range doc.List {
		rest, ok := strings.CutPrefix(c.Text, markerPrefix)
		if !ok {
			continue
		}

		kind, arg, _ := strings.Cut(rest, " ")
		pos := fset.Position(c.Pos())
		out = append(out, Marker{
			Recv: recv, Method: method, Kind: kind, Arg: strings.TrimSpace(arg),
			File: filepath.Base(pos.Filename), Line: pos.Line,
		})
	}

	return out
}

// UnplacedMocks returns the Provider fields that hold a mock
// ProviderMockDirsByField finds no directory for, sorted: a pkg.Mock or
// pkg.API from outside providers/, an embedded one, and a driver interface
// the factory sets to something other than a constructor call of a provider
// package.
func UnplacedMocks(root string, file *ast.File) []string {
	aliases := ImportAliases(file)
	placed := ProviderMockDirsByField(root, file, aliases)
	built := ConstructedFields(file)

	var out []string

	for _, f := range providerFields(file) {
		mock := isMockSelector(f.Type)
		if len(f.Names) == 0 && mock {
			out = append(out, selectorName(f.Type))
		}

		_, driver := DriverServiceName(aliases[selectorPkg(f.Type)])

		for _, n := range f.Names {
			if placed[n.Name] == "" && (mock || (driver && built[n.Name])) {
				out = append(out, n.Name)
			}
		}
	}

	sort.Strings(out)

	return out
}

// providerFields returns the field list of the factory struct.
func providerFields(file *ast.File) []*ast.Field {
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}

		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Name.Name != ProviderStruct {
				continue
			}

			if st, ok := ts.Type.(*ast.StructType); ok {
				return st.Fields.List
			}
		}
	}

	return nil
}

// isMockSelector reports a field type pkg.Mock or pkg.API, or a pointer to one.
func isMockSelector(expr ast.Expr) bool {
	name := selectorName(expr)

	return name == mockType || name == apiType
}

// selectorName extracts `Type` from a `*pkg.Type` or `pkg.Type` field type.
func selectorName(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}

	if sel, ok := expr.(*ast.SelectorExpr); ok {
		return sel.Sel.Name
	}

	return ""
}
