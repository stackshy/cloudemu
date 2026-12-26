package driver

import (
	"context"
	"encoding/json"
)

// Tags the wire handler writes and the provider reads: the names the client gave a
// disk and an image, and the JSON list of an instance's access configs.
const (
	GCPDiskNameTag      = "cloudemu:gcpDiskName"
	GCPImageNameTag     = "cloudemu:gcpImageName"
	GCPAccessConfigsTag = "cloudemu:gcp:accessconfigs"
)

// Scope types of a zonal and a regional resource, as resource paths name them.
const (
	GCPScopeZones   = "zones"
	GCPScopeRegions = "regions"
)

// GCPRegion is a Compute Engine region and the names of its zones.
type GCPRegion struct {
	Name  string
	Zones []string
}

// GCPLocationCatalog is an OPTIONAL, type-asserted capability implemented only by
// the GCP compute provider. It knows the regions and zones that exist.
type GCPLocationCatalog interface {
	// RegionsGCP returns every region.
	RegionsGCP() []GCPRegion
	// GetRegionGCP returns a region, or NotFound. project names the caller's
	// project in the error.
	GetRegionGCP(project, name string) (GCPRegion, error)
	// CheckZoneGCP returns NotFound when zone does not exist.
	CheckZoneGCP(project, zone string) error
	// CheckInstanceGroupManagerScopeGCP returns InvalidArgument when scopeType is
	// neither GCPScopeZones nor GCPScopeRegions, and NotFound when the zone or
	// region scope does not exist.
	CheckInstanceGroupManagerScopeGCP(project, scopeType, scope string) error
}

// GCPInstanceValidator is an OPTIONAL, type-asserted capability implemented only
// by the GCP compute provider. It applies Compute Engine's rules for instances.
type GCPInstanceValidator interface {
	// ValidateMachineTypeGCP checks the machineType of a new instance, a name or a
	// URL: InvalidArgument when it is missing or an invalid custom type, NotFound
	// when there is no such type.
	ValidateMachineTypeGCP(project, zone, machineType string) error
	// ValidateAccessConfigsGCP returns InvalidArgument when names, the access
	// configs of one network interface, are more than one. field is the request
	// field they came from.
	ValidateAccessConfigsGCP(field string, names []string) error
	// ValidateDiskSourceZoneGCP returns InvalidArgument when source, the reference
	// of a disk to attach, names another zone than instanceZone. field is the
	// request field it came from.
	ValidateDiskSourceZoneGCP(field, source, instanceZone string) error
	// ValidateSerialPortGCP returns InvalidArgument when port is not the number of
	// a serial port. An empty port is the default one.
	ValidateSerialPortGCP(port string) error
}

// GCPAccessConfigAdder is an OPTIONAL, type-asserted capability implemented only
// by the GCP compute provider (compute.instances.addAccessConfig).
type GCPAccessConfigAdder interface {
	// AddAccessConfigGCP gives the network interface nic of an instance its access
	// config, a JSON object. An interface that has one already is an
	// InvalidArgument.
	AddAccessConfigGCP(instanceID, nic string, config json.RawMessage) error
}

// GCPSnapshotValidator is an OPTIONAL, type-asserted capability implemented only
// by the GCP compute provider.
type GCPSnapshotValidator interface {
	// ValidateSnapshotNameGCP returns InvalidArgument when the name of a new
	// snapshot is missing or malformed.
	ValidateSnapshotNameGCP(name string) error
}

// GCPSourceDiskResolver is an OPTIONAL, type-asserted capability implemented only
// by the GCP compute provider.
type GCPSourceDiskResolver interface {
	// SourceDiskIDGCP returns the volume ID of the disk that sourceDisk, the source
	// of a new snapshot, names. A reference that names no project means a disk of
	// project. One without a disks segment is returned as it is. A missing
	// reference is an InvalidArgument, a missing disk NotFound.
	SourceDiskIDGCP(ctx context.Context, project, sourceDisk string) (string, error)
}

// GCPImageFinder is an OPTIONAL, type-asserted capability implemented only by the
// GCP compute provider.
type GCPImageFinder interface {
	// FindImageGCP returns the image called name of the project ctx addresses, or
	// the newest image of the family called name, or NotFound. project names that
	// project in the error.
	FindImageGCP(ctx context.Context, project, name string, family bool) (*ImageInfo, error)
}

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
	// given name, or NotFound.
	LookupMachineTypeGCP(name string) (GCPMachineType, error)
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

// GCPInstanceGroupManager is the in-memory record backing a zonal or regional GCE
// managed instance group (compute#instanceGroupManager). A regional group sets
// Region and leaves Zone empty. Only the fields the emulator
// round-trips are modeled: targetSize is the load-bearing one, since the
// Terraform google provider derives a GKE node pool's node_count by summing the
// targetSize of the MIGs its instanceGroupUrls point at. Host-dependent links
// (selfLink, zone URL, instanceGroup URL) are built by the wire handler from the
// request host, so they are not stored here. Spec keeps the insert body so a
// read echoes the fields the emulator does not model (versions, policies).
type GCPInstanceGroupManager struct {
	Project          string          `json:"project,omitempty"`
	Name             string          `json:"name"`
	Zone             string          `json:"zone"`
	Region           string          `json:"region,omitempty"`
	Spec             json.RawMessage `json:"spec,omitempty"`
	TargetSize       int             `json:"targetSize"`
	BaseInstanceName string          `json:"baseInstanceName,omitempty"`
	InstanceTemplate string          `json:"instanceTemplate,omitempty"`
	CreatedAt        string          `json:"createdAt,omitempty"`
}

// Scope returns the zone of a zonal group or the region of a regional one.
func (igm *GCPInstanceGroupManager) Scope() string {
	if igm.Zone != "" {
		return igm.Zone
	}

	return igm.Region
}

// GCPInstanceGroupManagerReader is an OPTIONAL, type-asserted capability
// implemented only by the GCP compute provider. The load-balancing handler reads
// managed instance groups through it to serve their instanceGroups resources. An
// empty project is the default project.
type GCPInstanceGroupManagerReader interface {
	// GetInstanceGroupManagerGCP returns a group by its zone or region and name.
	GetInstanceGroupManagerGCP(project, scope, name string) (GCPInstanceGroupManager, bool)
	// ListInstanceGroupManagersGCP returns the groups of a zone or region.
	ListInstanceGroupManagersGCP(project, scope string) []GCPInstanceGroupManager
	// AllInstanceGroupManagersGCP returns the groups of every zone and region.
	AllInstanceGroupManagersGCP(project string) []GCPInstanceGroupManager
}
