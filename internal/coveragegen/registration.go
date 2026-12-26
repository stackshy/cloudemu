package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

// driversStructName is the driver-bundle struct every server/<cloud>/<cloud>.go
// declares and passes to New.
const driversStructName = "Drivers"

// checkRegistrations cross-references, for every provider, the services its
// Provider factory actually implements (Service.Providers, populated by
// attachProviders) against the driver-typed fields server/<cloud>/<cloud>.go's
// Drivers struct declares AND reads inside New(), i.e. actually wires to a
// registered handler.
//
// A service with a driver interface and a populated provider field but no
// such field is a dead/absent wire handler: the backend implements the
// service in full, but no protocol on that cloud's wire server can ever reach
// it. This never fails the generator run; it returns human-readable warnings
// for the caller to surface.
func checkRegistrations(root string, services []*Service) ([]string, error) {
	var warnings []string

	for _, prov := range providerOrder {
		registered, err := registeredServices(root, prov)
		if err != nil {
			return nil, err
		}

		for _, svc := range services {
			// Provider-native services are, by construction, discovered from the
			// wire server's own registrations, so a dead-handler check is moot.
			if svc.Interface == providerNativeInterface {
				continue
			}

			native := svc.Providers[prov]
			if native == "" {
				continue
			}

			if !registered[svc.Name] {
				warnings = append(warnings, fmt.Sprintf(
					"coveragegen: %s implements service %q (as %s.%s) but server/%s/%s.go registers no wire handler for it",
					prov, svc.Name, prov, native, prov, prov))
			}
		}
	}

	return warnings, nil
}

// registeredServices returns the services a provider's wire server actually
// registers a handler for: the set of services backing a Drivers struct field
// that New() reads from its Drivers parameter.
func registeredServices(root, prov string) (map[string]bool, error) {
	factory := filepath.Join(root, "server", prov, prov+".go")

	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, factory, nil, 0)
	if err != nil {
		return nil, err
	}

	aliases := driverscan.ImportAliases(file)
	used := usedDriversFields(file)

	out := map[string]bool{}

	for _, field := range driverscan.StructFields(file, driversStructName) {
		if !used[field.Name] {
			continue
		}

		pkgPath, ok := aliases[field.PkgAlias]
		if !ok {
			continue
		}

		if svcName, ok := driverscan.DriverServiceName(pkgPath); ok {
			out[svcName] = true
			continue
		}

		if err := addBackendServices(out, root, pkgPath); err != nil {
			return nil, err
		}
	}

	return out, nil
}

// addBackendServices adds the services of the driver interfaces a handler
// package embeds in its Backend interface, for a Drivers field of that type.
func addBackendServices(out map[string]bool, root, pkgPath string) error {
	rel, ok := strings.CutPrefix(pkgPath, driverscan.ModulePath+"/server/")
	if !ok {
		return nil
	}

	files, err := driverscan.ParseDir(token.NewFileSet(), filepath.Join(root, "server", rel), 0)
	if err != nil {
		return err
	}

	for _, file := range files {
		aliases := driverscan.ImportAliases(file)

		for _, alias := range driverscan.EmbeddedPackages(file, "Backend") {
			if svcName, ok := driverscan.DriverServiceName(aliases[alias]); ok {
				out[svcName] = true
			}
		}
	}

	return nil
}

// usedDriversFields returns the field names referenced as `<param>.Field` in
// the server factory (see factoryFuncs), where <param> is each function's
// by-value Drivers parameter. A field only declared on Drivers but never read
// backs no handler.
func usedDriversFields(file *ast.File) map[string]bool {
	out := map[string]bool{}

	for _, fn := range factoryFuncs(file) {
		param := driversParamName(fn)

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, isIdent := sel.X.(*ast.Ident); isIdent && id.Name == param {
					out[sel.Sel.Name] = true
				}
			}

			return true
		})
	}

	return out
}

// factoryFuncs returns the functions that build a provider's wire server: New,
// plus any top-level function of the same file New hands its Drivers to (for
// example `newServer(d)`), followed transitively. Each has a body and a
// Drivers parameter.
func factoryFuncs(file *ast.File) []*ast.FuncDecl {
	var out []*ast.FuncDecl

	seen := map[string]bool{}

	var visit func(fn *ast.FuncDecl)

	visit = func(fn *ast.FuncDecl) {
		if fn == nil || fn.Body == nil || seen[fn.Name.Name] {
			return
		}

		seen[fn.Name.Name] = true

		param := driversParamName(fn)
		if param == "" {
			return
		}

		out = append(out, fn)

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if callee, isIdent := call.Fun.(*ast.Ident); isIdent && passesIdent(call, param) {
					visit(driverscan.FindFunc(file, callee.Name))
				}
			}

			return true
		})
	}

	visit(driverscan.FindFunc(file, "New"))

	return out
}

// passesIdent reports whether call passes the identifier name as an argument.
func passesIdent(call *ast.CallExpr, name string) bool {
	for _, arg := range call.Args {
		if id, ok := arg.(*ast.Ident); ok && id.Name == name {
			return true
		}
	}

	return false
}

// driversParamName returns the name of fn's by-value `Drivers` parameter, or
// "" if it has none.
func driversParamName(fn *ast.FuncDecl) string {
	if fn.Type.Params == nil {
		return ""
	}

	for _, field := range fn.Type.Params.List {
		id, ok := field.Type.(*ast.Ident)
		if !ok || id.Name != driversStructName || len(field.Names) == 0 {
			continue
		}

		return field.Names[0].Name
	}

	return ""
}
