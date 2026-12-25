package main

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

// attachProviders reads each provider factory struct and records, per service,
// the native field name each provider exposes it under (e.g. storage -> S3).
func attachProviders(root string, services map[string]*Service) error {
	known := surfaces(services)

	for _, prov := range providerOrder {
		if err := attachProvider(root, prov, services, known); err != nil {
			return err
		}
	}

	return nil
}

func attachProvider(root, prov string, services map[string]*Service, known []driverscan.Surface) error {
	factory := filepath.Join(root, "providers", prov, prov+".go")
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, factory, nil, 0)
	if err != nil {
		return err
	}

	aliases := driverscan.ImportAliases(file)
	built := driverscan.ConstructedFields(file)
	mockDirs := driverscan.ProviderMockDirsByField(root, prov, file, aliases)

	for _, field := range driverscan.StructFields(file, driverscan.ProviderStruct) {
		pkgPath, ok := aliases[field.PkgAlias]
		if !ok || !built[field.Name] {
			continue
		}

		svc := services[driverscan.ResolveField(root, prov, pkgPath, known)]
		if svc == nil {
			continue
		}

		svc.Providers[prov] = field.Name

		if dir := mockDirs[field.Name]; dir != "" {
			if svc.providerMethods == nil {
				svc.providerMethods = map[string]map[string]bool{}
			}

			svc.providerMethods[prov] = driverscan.MockMethods(dir)

			if err := addNativeCapabilities(svc, dir); err != nil {
				return err
			}
		}
	}

	return nil
}

// surfaces lists every service with the operations a mock must cover to
// implement it, in name order so a tie resolves the same way on every run.
func surfaces(services map[string]*Service) []driverscan.Surface {
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}

	sort.Strings(names)

	out := make([]driverscan.Surface, 0, len(names))
	for _, name := range names {
		out = append(out, driverscan.Surface{Service: services[name].Name, Operations: services[name].Operations})
	}

	return out
}

// addNativeCapabilities lists the interfaces of a provider-native driver
// package next to the mock (providers/<prov>/<pkg>/driver) as optional
// capabilities of the portable service that mock backs.
func addNativeCapabilities(svc *Service, mockDir string) error {
	ifaces, err := driverscan.NativeInterfaces(mockDir)
	if err != nil || len(ifaces) == 0 {
		return err
	}

	have := map[string]bool{}
	for _, c := range svc.Capabilities {
		have[c.Name] = true
	}

	for _, iface := range ifaces {
		if !have[iface.Name] {
			svc.Capabilities = append(svc.Capabilities, Capability{Name: iface.Name, Doc: iface.Doc, Operations: iface.Operations})
		}
	}

	sort.Slice(svc.Capabilities, func(i, j int) bool { return svc.Capabilities[i].Name < svc.Capabilities[j].Name })

	return nil
}
