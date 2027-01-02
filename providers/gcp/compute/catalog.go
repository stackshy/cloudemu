package compute

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	scopeRegions = "regions"
	scopeZones   = "zones"
)

var _ driver.GCPCatalog = (*Mock)(nil)

// GetRegionGCP implements driver.GCPCatalog.
func (m *Mock) GetRegionGCP(ctx context.Context, name string) (*driver.GCPRegion, error) {
	r, ok := driver.FindGCPRegion(name)
	if !ok {
		return nil, notFoundAt("projects/" + m.project(ctx) + "/regions/" + name)
	}

	return &r, nil
}

// GetZoneGCP implements driver.GCPCatalog.
func (m *Mock) GetZoneGCP(ctx context.Context, name string) (*driver.GCPZone, error) {
	if err := m.checkZone(ctx, name); err != nil {
		return nil, err
	}

	return &driver.GCPZone{Name: name, Region: name[:strings.LastIndex(name, "-")]}, nil
}

// GetMachineTypeGCP implements driver.GCPCatalog.
func (*Mock) GetMachineTypeGCP(_ context.Context, name string) (*driver.GCPMachineType, error) {
	mt, ok := LookupMachineType(name)
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, "unknown machine type: "+name)
	}

	return &mt, nil
}

// GetZonalMachineTypeGCP implements driver.GCPZonalMachineTypes.
//
//cloudemu:name GetMachineTypeGCP
func (m *Mock) GetZonalMachineTypeGCP(ctx context.Context, zone, name string) (*driver.GCPMachineType, error) {
	if err := m.checkZone(ctx, zone); err != nil {
		return nil, err
	}

	return m.GetMachineTypeGCP(ctx, name)
}

// ListMachineTypesGCP implements driver.GCPCatalog.
func (m *Mock) ListMachineTypesGCP(ctx context.Context, zone string) ([]driver.GCPMachineType, error) {
	if err := m.checkZone(ctx, zone); err != nil {
		return nil, err
	}

	return PredefinedMachineTypes(), nil
}

// ListAutoscalersGCP implements driver.GCPCatalog.
func (m *Mock) ListAutoscalersGCP(ctx context.Context, scope, location string) ([]driver.GCPAutoscaler, error) {
	if err := m.checkLocation(ctx, scope, location); err != nil {
		return nil, err
	}

	return []driver.GCPAutoscaler{}, nil
}

// checkLocation returns NotFound when location is no zone or, for the scope
// "regions", no region.
func (m *Mock) checkLocation(ctx context.Context, scope, location string) error {
	if scope == scopeRegions {
		_, err := m.GetRegionGCP(ctx, location)

		return err
	}

	return m.checkZone(ctx, location)
}

// ListDiskTypesGCP implements driver.GCPCatalog.
func (m *Mock) ListDiskTypesGCP(ctx context.Context, scope, location string) ([]driver.GCPDiskType, error) {
	if scope == scopeRegions {
		if _, err := m.GetRegionGCP(ctx, location); err != nil {
			return nil, err
		}

		return driver.GCPRegionalDiskTypes(), nil
	}

	if scope != scopeZones || !driver.KnownGCPZone(location) {
		return nil, notFoundAt("projects/" + m.project(ctx) + "/" + scope + "/" + location)
	}

	return driver.GCPZonalDiskTypes(), nil
}

// GetPublicImageGCP implements driver.GCPCatalog.
func (*Mock) GetPublicImageGCP(_ context.Context, project, name string) (*driver.GCPPublicImage, error) {
	img, ok := driver.GetGCPPublicImage(project, name)
	if !ok {
		return nil, notFoundAt("projects/" + project + "/global/images/" + name)
	}

	return &img, nil
}

// PublicImageFromFamilyGCP implements driver.GCPCatalog.
func (*Mock) PublicImageFromFamilyGCP(_ context.Context, project, family string) (*driver.GCPPublicImage, error) {
	img, ok := driver.GCPPublicImageFromFamily(project, family)
	if !ok {
		return nil, notFoundAt("projects/" + project + "/global/images/family/" + family)
	}

	return &img, nil
}
