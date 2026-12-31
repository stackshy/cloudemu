package driver

import "context"

// OCICompute is the part of OCI Compute whose requests the portable driver
// cannot express.
type OCICompute interface {
	LaunchOCIInstance(ctx context.Context, spec OCILaunch) (*Instance, error)
	GetOCIInstance(ctx context.Context, id string) (*Instance, error)
	FindOCIInstances(ctx context.Context, filter OCIInstanceFilter) ([]Instance, error)
	UpdateOCIInstance(ctx context.Context, id string, upd OCIInstanceUpdate) (*Instance, error)

	GetOCIVolume(ctx context.Context, id string) (*VolumeInfo, error)
	// GetVolumeBackup reads a backup of a boot volume or of a block volume. A
	// backup of the other kind is not found.
	GetVolumeBackup(ctx context.Context, id string, boot bool) (*SnapshotInfo, error)

	SaveInstanceConfiguration(ctx context.Context, spec OCIInstanceConfigurationSpec) (*OCIInstanceConfiguration, error)

	// MoveOCIResource moves a resource to another compartment. resourceType is
	// the type segment its OCID must have.
	MoveOCIResource(ctx context.Context, resourceType, id, compartmentID string) error
}

// OCILaunch is OCI's launch request.
type OCILaunch struct {
	CompartmentID string
	Config        InstanceConfig
	Details       OCIInstanceDetails
}

// OCIInstanceFilter narrows and orders an instance listing. SortBy is
// TIMECREATED (the default) or DISPLAYNAME, SortOrder ASC or DESC. Without an
// order, times go newest first and names go up.
type OCIInstanceFilter struct {
	CompartmentID string
	DisplayName   string
	Filters       []DescribeFilter
	SortBy        string
	SortOrder     string
}

// OCIInstanceUpdate changes an instance. Empty fields leave the value alone.
type OCIInstanceUpdate struct {
	Shape string
	// Tags replaces all tags unless it is nil.
	Tags             map[string]string
	DisplayName      string
	FaultDomain      string
	Metadata         map[string]string
	ExtendedMetadata map[string]any
	ShapeConfig      *OCIShapeConfig
	AgentConfig      *OCIAgentConfig
}

// OCIInstanceConfigurationSpec describes a new instance configuration.
type OCIInstanceConfigurationSpec struct {
	CompartmentID string
	DisplayName   string
	// InstanceType is "compute", the default.
	InstanceType string
	Launch       *OCILaunchSpec
	Tags         map[string]string
}

// OCIInstanceActions are the ways OCI ends or resets an instance that the portable
// driver cannot tell apart.
type OCIInstanceActions interface {
	SoftStopInstance(ctx context.Context, id string) error
	SoftResetInstance(ctx context.Context, id string) error
	TerminateInstance(ctx context.Context, id string, preserveBootVolume bool) error
}
