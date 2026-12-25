package driver

// GCPMachineType is a predefined or custom Compute Engine machine type. MemoryMb
// is 0 when Google does not publish the memory of the type.
type GCPMachineType struct {
	Name        string
	Description string
	GuestCPUs   int64
	MemoryMb    int64
}

// GCPMachineTypeCatalog is an OPTIONAL, type-asserted capability implemented
// only by the GCP compute provider. It serves the machine types instances can
// use (compute.machineTypes get and list).
type GCPMachineTypeCatalog interface {
	// LookupMachineTypeGCP returns the predefined or custom machine type of the
	// given name, or false when there is none.
	LookupMachineTypeGCP(name string) (GCPMachineType, bool)
	// PredefinedMachineTypesGCP returns every predefined machine type, sorted by
	// name.
	PredefinedMachineTypesGCP() []GCPMachineType
}

// GCPLabelValidator is an OPTIONAL, type-asserted capability implemented only by
// the GCP compute provider. It applies Compute Engine's label rules.
type GCPLabelValidator interface {
	// ValidateLabelsGCP returns InvalidArgument when labels are too many or one
	// has an invalid key or value. field is the request field they came from, as
	// the error names it.
	ValidateLabelsGCP(field string, labels map[string]string) error
}

// GCPPublicImageCatalog is an OPTIONAL, type-asserted capability implemented only
// by the GCP compute provider. It tells the projects that publish Google's public
// images, such as debian-cloud, from the caller's own.
type GCPPublicImageCatalog interface {
	// IsPublicImageProjectGCP reports whether project is a public image project.
	IsPublicImageProjectGCP(project string) bool
}
