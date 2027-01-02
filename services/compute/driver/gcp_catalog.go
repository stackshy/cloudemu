package driver

import "context"

// GCPCatalog is what Google Cloud offers, which no caller can change. A name it
// does not have is a NotFound.
type GCPCatalog interface {
	GetRegionGCP(ctx context.Context, name string) (*GCPRegion, error)
	GetZoneGCP(ctx context.Context, name string) (*GCPZone, error)
	// GetMachineTypeGCP returns a predefined or custom machine type.
	GetMachineTypeGCP(ctx context.Context, name string) (*GCPMachineType, error)
	// ListMachineTypesGCP returns the predefined machine types of a zone, by
	// name.
	ListMachineTypesGCP(ctx context.Context, zone string) ([]GCPMachineType, error)
	// ListAutoscalersGCP returns the autoscalers of a zone or, for the scope
	// "regions", of a region. None can be created, so the list is empty.
	ListAutoscalersGCP(ctx context.Context, scope, location string) ([]GCPAutoscaler, error)
	// ListDiskTypesGCP returns the disk types of a zone or, for the scope
	// "regions", of a region. No other scope has any.
	ListDiskTypesGCP(ctx context.Context, scope, location string) ([]GCPDiskType, error)
	// GetPublicImageGCP returns an image of a public image project.
	GetPublicImageGCP(ctx context.Context, project, name string) (*GCPPublicImage, error)
	PublicImageFromFamilyGCP(ctx context.Context, project, family string) (*GCPPublicImage, error)
}

// GCPZonalMachineTypes extends GCPCatalog with a zone-aware lookup.
type GCPZonalMachineTypes interface {
	// GetZonalMachineTypeGCP checks the zone before looking up the machine type.
	GetZonalMachineTypeGCP(ctx context.Context, zone, name string) (*GCPMachineType, error)
}

// GCPAutoscaler is an autoscaler of a managed instance group.
type GCPAutoscaler struct {
	Name string
}

// GCPZone is one Google Cloud zone.
type GCPZone struct {
	Name   string
	Region string
}
