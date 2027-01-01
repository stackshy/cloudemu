package driver

// Internal tag keys carrying OCI attributes the portable projections have no
// field for. They are stripped from freeformTags on the wire.
const (
	// OCITagDisplayName is the OCI display name of a resource whose portable
	// projection has no name field.
	OCITagDisplayName = "cloudemu:ociDisplayName"
	// OCITagBootVolumeSizeInGBs carries a launch's sourceDetails.bootVolumeSizeInGBs
	// to the boot volume it creates. It is not kept on the instance.
	OCITagBootVolumeSizeInGBs = "cloudemu:ociBootVolumeSizeInGBs"
)

// Actions an instance pool accepts.
const (
	OCIPoolActionStart = "START"
	OCIPoolActionStop  = "STOP"
	OCIPoolActionReset = "RESET"
	// The soft actions ask the guest first, which a mock with no guest cannot
	// tell apart from the hard ones.
	OCIPoolActionSoftStop  = "SOFTSTOP"
	OCIPoolActionSoftReset = "SOFTRESET"
)

// OCIShape is an OCI compute shape. Flexible shapes carry an OCPU and memory
// range the caller picks a point in; fixed shapes report the same value for
// both ends.
type OCIShape struct {
	Name                      string
	ProcessorDescription      string
	OCPUs                     float32
	MemoryInGBs               float32
	NetworkingBandwidthInGbps float32
	MaxVNICAttachments        int
	IsFlexible                bool
	MinOCPUs                  float32
	MaxOCPUs                  float32
	MinMemoryInGBs            float32
	MaxMemoryInGBs            float32
	// MaxMemoryPerOCPU caps memory against the OCPUs chosen; 0 sets no cap.
	MaxMemoryPerOCPU float32
}

// OCIShapeConfig is the OCPU and memory a flexible shape was launched with.
type OCIShapeConfig struct {
	OCPUs                     float32
	MemoryInGBs               float32
	NetworkingBandwidthInGbps float32
}

// OCISourceDetails names what an instance or boot volume was created from.
type OCISourceDetails struct {
	// SourceType is "image", "bootVolume", "volume", "volumeBackup" or
	// "bootVolumeBackup".
	SourceType string
	ID         string
	// BootVolumeSizeInGBs overrides the image's default boot volume size.
	BootVolumeSizeInGBs int
}

// OCIAgentConfig is the Oracle Cloud Agent configuration on an instance.
type OCIAgentConfig struct {
	IsMonitoringDisabled  bool
	IsManagementDisabled  bool
	AreAllPluginsDisabled bool
}

// OCIInstanceDetails is OCI's view of an instance: everything the portable
// Instance projection has no field for.
type OCIInstanceDetails struct {
	DisplayName        string
	AvailabilityDomain string
	FaultDomain        string
	// Metadata is OCI's instance metadata. An SSH public key lives here under
	// ssh_authorized_keys; OCI models no key pair resource.
	Metadata         map[string]string
	ExtendedMetadata map[string]any //clonegen:tree
	ShapeConfig      *OCIShapeConfig
	SourceDetails    OCISourceDetails
	AgentConfig      *OCIAgentConfig
	// IsPreemptible marks a preemptible instance, OCI's spot equivalent.
	IsPreemptible bool
	// PreserveBootVolume is the terminate-time choice recorded on the
	// instance, so the boot volume survives a TerminateInstance that asked it.
	PreserveBootVolume bool
	DedicatedVMHostID  string
	// BootVolumeID is the boot volume created with the instance.
	BootVolumeID string
	// VNICID is the primary VNIC placed in the instance's subnet.
	VNICID string
	// HostnameLabel is the DNS label of the primary VNIC.
	HostnameLabel string
	// InstancePoolID is set when the instance is a member of an instance pool.
	InstancePoolID string
	// InstanceConfigurationID is set when the instance was launched from one.
	InstanceConfigurationID string
}

// OCIVolumeAttachment is OCI's block volume attachment, a resource with its own
// OCID. The portable driver models an attachment as two fields on the volume.
type OCIVolumeAttachment struct {
	ID                             string
	InstanceID                     string
	VolumeID                       string
	AvailabilityDomain             string
	DisplayName                    string
	Device                         string
	AttachmentType                 string
	IsReadOnly                     bool
	IsShareable                    bool
	IsPVEncryptionInTransitEnabled bool
	LifecycleState                 string
	TimeCreated                    string
	// IPv4, IQN and Port are the iSCSI target a guest logs in to; set only
	// for an iscsi attachment.
	IPv4 string
	IQN  string
	Port int
}

// OCIBootVolume is the volume an instance boots from. OCI creates one with every
// instance and lets it outlive the instance.
type OCIBootVolume struct {
	ID                 string
	AvailabilityDomain string
	DisplayName        string
	SizeInGBs          int
	VpusPerGB          int
	ImageID            string
	SourceDetails      OCISourceDetails
	VolumeGroupID      string
	LifecycleState     string
	IsHydrated         bool
	TimeCreated        string
	Tags               map[string]string
}

// OCIBootVolumeAttachment ties a boot volume to the instance booting from it.
type OCIBootVolumeAttachment struct {
	ID                 string
	InstanceID         string
	BootVolumeID       string
	AvailabilityDomain string
	DisplayName        string
	LifecycleState     string
	TimeCreated        string
}

// OCIVolumeGroup is a consistency group of block and boot volumes.
type OCIVolumeGroup struct {
	ID                 string
	AvailabilityDomain string
	DisplayName        string
	VolumeIDs          []string
	SizeInGBs          int
	SourceType         string
	SourceID           string
	LifecycleState     string
	TimeCreated        string
	Tags               map[string]string
}

// OCIVNICAttachment ties an instance to the VNIC the VCN service created for it.
type OCIVNICAttachment struct {
	ID                 string
	InstanceID         string
	VNICID             string
	SubnetID           string
	AvailabilityDomain string
	DisplayName        string
	NICIndex           int
	LifecycleState     string
	TimeCreated        string
}

// OCIInstancePool is OCI's managed group of identical instances, the equivalent
// of an auto-scaling group.
type OCIInstancePool struct {
	ID                      string
	DisplayName             string
	InstanceConfigurationID string
	Size                    int
	LifecycleState          string
	Placements              []OCIPoolPlacement
	LoadBalancers           []OCIPoolLoadBalancer
	InstanceIDs             []string
	TimeCreated             string
	Tags                    map[string]string
}

// OCIPoolPlacement is where an instance pool places its instances.
type OCIPoolPlacement struct {
	AvailabilityDomain string
	PrimarySubnetID    string
	FaultDomains       []string
}

// OCIPoolLoadBalancer attaches an instance pool's instances to a backend set.
type OCIPoolLoadBalancer struct {
	ID             string
	LoadBalancerID string
	BackendSetName string
	Port           int
	VNICSelection  string
	LifecycleState string
}

// OCIInstanceConfiguration is OCI's saved launch specification, the equivalent of
// a launch template.
type OCIInstanceConfiguration struct {
	ID          string
	DisplayName string
	// InstanceType is the configuration's source, always "compute".
	InstanceType string
	Launch       OCILaunchSpec
	TimeCreated  string
	Tags         map[string]string
}

// OCILaunchSpec is the instance an instance configuration launches.
type OCILaunchSpec struct {
	// CompartmentID is where a launch from the configuration lands; empty
	// means the configuration's own compartment.
	CompartmentID      string
	AvailabilityDomain string
	FaultDomain        string
	DisplayName        string
	Shape              string
	ShapeConfig        *OCIShapeConfig
	ImageID            string
	SubnetID           string
	NSGIDs             []string
	Metadata           map[string]string
	IsPreemptible      bool
	Tags               map[string]string
}

// OCIPoolInstance is a member of an instance pool as ListInstancePoolInstances
// reports it.
type OCIPoolInstance struct {
	ID                   string
	InstanceID           string
	AvailabilityDomain   string
	DisplayName          string
	Shape                string
	State                string
	LoadBalancerBackends []string
	TimeCreated          string
}

// OCIUpdate is a partial update: a nil pointer leaves the field alone.
type OCIUpdate struct {
	DisplayName *string
	Tags        map[string]string
	// ChangesLaunch is set when the update of an instance configuration names
	// launch details, which OCI never changes.
	ChangesLaunch bool
}

// OCIImage is OCI's view of a machine image: the attributes the portable
// ImageInfo has no field for.
type OCIImage struct {
	ID                     string
	DisplayName            string
	OperatingSystem        string
	OperatingSystemVersion string
	LaunchMode             string
	SizeInMBs              int
	BaseImageID            string
	CompartmentID          string
	// IsPlatform marks one of OCI's own images, which every compartment sees.
	IsPlatform     bool
	LifecycleState string
	TimeCreated    string
	Tags           map[string]string
}
