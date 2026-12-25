package main

import (
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"sort"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

// collectServices walks services/<name>/driver and builds a Service per driver package.
func collectServices(servicesDir string) (map[string]*Service, error) {
	entries, err := os.ReadDir(servicesDir)
	if err != nil {
		return nil, err
	}

	out := make(map[string]*Service)

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}

		driverDir := filepath.Join(servicesDir, e.Name(), "driver")
		if _, statErr := os.Stat(driverDir); statErr != nil {
			continue
		}

		svc, buildErr := buildService(servicesDir, e.Name(), driverDir)
		if buildErr != nil {
			return nil, buildErr
		}

		if svc != nil {
			out[e.Name()] = svc
		}
	}

	return out, nil
}

func buildService(servicesDir, name, driverDir string) (*Service, error) {
	ifaces, err := driverscan.ParseInterfaces(driverDir)
	if err != nil {
		return nil, err
	}

	if len(ifaces) == 0 {
		return nil, nil
	}

	primaryName := primaryInterface(filepath.Join(servicesDir, name), ifaces)
	svc := &Service{
		Name:      name,
		Interface: primaryName,
		Providers: map[string]string{},
	}

	for _, iface := range ifaces {
		if iface.Name == primaryName {
			svc.Operations = iface.Operations
			continue
		}

		svc.Capabilities = append(svc.Capabilities, Capability{
			Name:       iface.Name,
			Doc:        iface.Doc,
			Operations: iface.Operations,
		})
	}

	sort.Slice(svc.Capabilities, func(i, j int) bool { return svc.Capabilities[i].Name < svc.Capabilities[j].Name })

	return svc, nil
}

// primaryInterface picks the interface the portable package actually stores as
// its driver (referenced as `driver.<Name>`); falls back to the largest interface.
func primaryInterface(portableDir string, ifaces []driverscan.Interface) string {
	if ref := referencedInterface(portableDir, ifaces); ref != "" {
		return ref
	}

	largest := ifaces[0].Name
	for _, i := range ifaces {
		if len(i.Operations) > lenMethods(ifaces, largest) {
			largest = i.Name
		}
	}

	return largest
}

func lenMethods(ifaces []driverscan.Interface, name string) int {
	for _, i := range ifaces {
		if i.Name == name {
			return len(i.Operations)
		}
	}

	return 0
}

// referencedInterface returns the driver interface the portable package holds as
// its backend: the one used as a struct-field or parameter type (e.g.
// `driver driver.Networking`), the most-referenced such type. Only type
// positions count, so an optional capability a wrapper probes for via a type
// assertion (`x.(driver.NetworkInterfaces)`) is never mistaken for the primary.
func referencedInterface(portableDir string, ifaces []driverscan.Interface) string {
	files, err := driverscan.ParseDir(token.NewFileSet(), portableDir, 0)
	if err != nil {
		return ""
	}

	known := map[string]int{}
	for _, i := range ifaces {
		known[i.Name] = 0
	}

	for _, file := range files {
		countFieldTypes(file, known)
	}

	// Iterate in sorted name order so a tie in reference count resolves
	// deterministically (map iteration order is random and would otherwise flip
	// the chosen interface between runs when two are referenced equally often).
	names := make([]string, 0, len(known))
	for name := range known {
		names = append(names, name)
	}

	sort.Strings(names)

	best, bestN := "", 0
	for _, name := range names {
		if known[name] > bestN {
			best, bestN = name, known[name]
		}
	}

	return best
}

// countFieldTypes counts, per known interface, how often it is the type of a
// struct field, function parameter, or result (every ast.Field carries a type),
// i.e. where the package stores or consumes the interface. A type assertion is
// an expression, not a field, so it never counts.
func countFieldTypes(file *ast.File, known map[string]int) {
	ast.Inspect(file, func(n ast.Node) bool {
		field, ok := n.(*ast.Field)
		if !ok {
			return true
		}

		if name := selectorType(field.Type); name != "" {
			if _, tracked := known[name]; tracked {
				known[name]++
			}
		}

		return true
	})
}

// selectorType returns the selector name for a `pkg.Name` type expression,
// unwrapping a leading pointer, else "".
func selectorType(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}

	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return ""
	}

	return sel.Sel.Name
}
