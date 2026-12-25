package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
)

var (
	errNoPrimary     = errors.New("no exported interface is marked //cloudemu:primary")
	errManyPrimaries = errors.New("more than one interface is marked //cloudemu:primary")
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

		svc, buildErr := buildService(e.Name(), driverDir)
		if buildErr != nil {
			return nil, buildErr
		}

		if svc != nil {
			out[e.Name()] = svc
		}
	}

	return out, nil
}

func buildService(name, driverDir string) (*Service, error) {
	ifaces, err := driverscan.ParseInterfaces(driverDir)
	if err != nil {
		return nil, err
	}

	if len(ifaces) == 0 {
		return nil, nil
	}

	primaryName, err := primaryInterface(driverDir, ifaces)
	if err != nil {
		return nil, err
	}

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

// primaryInterface returns the one interface of a driver package marked
// //cloudemu:primary: the surface a mock implements to back the service.
// Every other exported interface is an optional capability.
func primaryInterface(driverDir string, ifaces []driverscan.Interface) (string, error) {
	var marked []string

	for _, i := range ifaces {
		if i.Primary {
			marked = append(marked, i.Name)
		}
	}

	switch len(marked) {
	case 1:
		return marked[0], nil
	case 0:
		return "", fmt.Errorf("%s: %w", driverDir, errNoPrimary)
	}

	return "", fmt.Errorf("%s: %w: %s", driverDir, errManyPrimaries, strings.Join(marked, ", "))
}
