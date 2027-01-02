package driver

import (
	"cmp"
	"context"
	"encoding/json"
)

// GCPResources finds Compute Engine resources by name and checks new ones. A
// New method runs every check of an insert, so a refused request leaves
// nothing behind, and returns what the create call of the portable driver
// takes. An empty zone matches every zone.
type GCPResources interface {
	FindInstanceGCP(ctx context.Context, name, zone string) (*Instance, error)
	FindDiskGCP(ctx context.Context, name, zone string) (*VolumeInfo, error)
	FindImageGCP(ctx context.Context, name string) (*ImageInfo, error)
	FindSnapshotGCP(ctx context.Context, name string) (*SnapshotInfo, error)

	NewDiskGCP(ctx context.Context, d *GCPNewDisk) (*VolumeConfig, error)
	NewImageGCP(ctx context.Context, i *GCPNewImage) (*ImageConfig, error)
	NewSnapshotGCP(ctx context.Context, s *GCPNewSnapshot) (*SnapshotConfig, error)
	NewInstanceGCP(ctx context.Context, i *GCPNewInstance) (*InstanceConfig, error)
	// FindSourceDiskGCP returns the disk that source, the reference of a disk to
	// attach, names for an instance in zone. A reference to another zone is an
	// InvalidArgument; field names the request field it came from.
	FindSourceDiskGCP(ctx context.Context, field, source, zone string) (*VolumeInfo, error)
	// ListInstancesGCP returns the instances of a zone. A zone Compute Engine
	// does not have is a NotFound.
	ListInstancesGCP(ctx context.Context, zone string) ([]Instance, error)
	// GetSerialPortOutputGCP returns what an instance wrote to a serial port.
	// An empty port is the default one; a port an instance does not have is an
	// InvalidArgument.
	GetSerialPortOutputGCP(ctx context.Context, instanceID, port string) ([]byte, error)
	// CheckNetworkInterfaceGCP refuses a network interface an instance does
	// not have.
	CheckNetworkInterfaceGCP(ctx context.Context, name string) error
	// NewInstanceDiskGCP is the disk that initializeParams of d describe.
	NewInstanceDiskGCP(ctx context.Context, name, zone string, d *GCPAttachedDisk) (*VolumeConfig, error)
	// CheckMachineTypeGCP takes a machine type as a bare name or a URL.
	CheckMachineTypeGCP(ctx context.Context, zone, machineType string) error
	// NormalizeSchedulingGCP checks a scheduling block and fills its defaults;
	// nil is the block of a regular instance.
	NormalizeSchedulingGCP(ctx context.Context, s *GCPScheduling) (*GCPScheduling, error)
}

// GCPInstanceSettings changes one setting of an instance, each checked under
// the lock of the instance.
type GCPInstanceSettings interface {
	// SetInstanceLabelsGCP writes the labels of a request (instances.setLabels):
	// every entry of set is checked as a label, and the remove keys are dropped.
	SetInstanceLabelsGCP(ctx context.Context, instanceID string, set map[string]string, remove []string) error
	// ReplaceInstanceGCP makes an instance what in says. A change that needs a
	// restart is refused on a running instance unless in allows one.
	ReplaceInstanceGCP(ctx context.Context, instanceID string, in *GCPInstanceReplacement) error
	SetMachineTypeGCP(ctx context.Context, instanceID, machineType string) error
	// RenameInstanceGCP renames a stopped instance whose name is current.
	RenameInstanceGCP(ctx context.Context, instanceID, current, name string) error
	// SetSchedulingGCP lays a JSON scheduling block over the current one.
	SetSchedulingGCP(ctx context.Context, instanceID string, change json.RawMessage) error
	UpdateShieldedConfigGCP(ctx context.Context, instanceID string, change *GCPShieldedConfig) error

	// DetachDeviceGCP detaches the disk an instance has as device.
	DetachDeviceGCP(ctx context.Context, instanceID, device string) error
	// DiskOfDeviceGCP returns the id SetDiskAutoDeleteGCP takes for the disk an
	// instance has as device.
	DiskOfDeviceGCP(ctx context.Context, instanceID, device string) (string, error)

	AddAccessConfigGCP(ctx context.Context, instanceID string, ac *GCPAccessConfig) error
	// UpdateAccessConfigGCP changes the PTR settings of the config ac names.
	UpdateAccessConfigGCP(ctx context.Context, instanceID string, ac *GCPAccessConfig) error
	DeleteAccessConfigGCP(ctx context.Context, instanceID, name string) error
	// SetDeletionProtectionGCP turns the deletion protection of an instance on
	// or off. nil turns it on, as instances.setDeletionProtection does.
	SetDeletionProtectionGCP(ctx context.Context, instanceID string, enabled *bool) error
}

// GCPAccessConfigDeletion extends GCPInstanceSettings with deletion by interface.
type GCPAccessConfigDeletion interface {
	// DeleteInterfaceAccessConfigGCP removes the config and returns the instance ID for the operation.
	DeleteInterfaceAccessConfigGCP(ctx context.Context, zone, instance, networkInterface, name string) (string, error)
}

// GCPNewDisk is a disks.insert request. Type and the sources are names, paths
// or URLs.
type GCPNewDisk struct {
	Name   string
	Zone   string
	Type   string
	SizeGb int
	// HasSizeGb says that the request gave a size, so a size of 0 is refused
	// instead of being read as none.
	HasSizeGb      bool
	SourceImage    string
	SourceSnapshot string
	Description    string
	Labels         map[string]string
}

// GCPNewImage is an images.insert request. It needs one source.
type GCPNewImage struct {
	Name           string
	SourceDisk     string
	SourceSnapshot string
	SourceImage    string
	RawDisk        bool
	Family         string
	Description    string
	DiskSizeGb     int
	Labels         map[string]string
}

// GCPNewSnapshot is a snapshots.insert request.
type GCPNewSnapshot struct {
	Name       string
	SourceDisk string
	// DiskID is the driver id of the source disk when the caller has it.
	DiskID string
	Labels map[string]string
}

// GCPNewInstance is an instances.insert request. Tags holds the labels and
// whatever else the caller keeps on the instance.
type GCPNewInstance struct {
	InstanceConfig
	Name               string
	Zone               string
	Labels             map[string]string
	Hostname           string
	MinCPUPlatform     string
	DeletionProtection bool
	Disks              []GCPAttachedDisk
	AccessConfigs      []GCPAccessConfig
	Scheduling         *GCPScheduling
	Shielded           *GCPShieldedConfig
}

// The structs below have the JSON form of the Compute Engine API. An instance
// keeps them in its tags in that form.

// GCPAttachedDisk is compute#attachedDisk.
type GCPAttachedDisk struct {
	Kind             string                   `json:"kind,omitempty"`
	Boot             bool                     `json:"boot,omitempty"`
	AutoDelete       bool                     `json:"autoDelete"`
	DeviceName       string                   `json:"deviceName,omitempty"`
	Index            int                      `json:"index,omitempty"`
	Source           string                   `json:"source,omitempty"`
	DiskSizeGb       string                   `json:"diskSizeGb,omitempty"`
	Type             string                   `json:"type,omitempty"`
	Mode             string                   `json:"mode,omitempty"`
	Interface        string                   `json:"interface,omitempty"`
	InitializeParams *GCPDiskInitializeParams `json:"initializeParams,omitempty"`
}

// GCPDiskInitializeParams describes a disk made with its instance.
type GCPDiskInitializeParams struct {
	DiskName    string `json:"diskName,omitempty"`
	SourceImage string `json:"sourceImage,omitempty"`
	DiskType    string `json:"diskType,omitempty"`
	DiskSizeGb  string `json:"diskSizeGb,omitempty"`
}

// GCPAccessConfig is compute#accessConfig, an external IP.
type GCPAccessConfig struct {
	Kind        string `json:"kind,omitempty"`
	Type        string `json:"type,omitempty"`
	Name        string `json:"name,omitempty"`
	NatIP       string `json:"natIP,omitempty"`
	NetworkTier string `json:"networkTier,omitempty"`

	SetPublicPtr        bool   `json:"setPublicPtr,omitempty"`
	PublicPtrDomainName string `json:"publicPtrDomainName,omitempty"`

	// Interface names the interface a change of the config is for; nil is the
	// only one.
	Interface *string `json:"-"`
}

// GCPScheduling is compute#scheduling. A nil AutomaticRestart is unset.
type GCPScheduling struct {
	AutomaticRestart          *bool           `json:"automaticRestart,omitempty"`
	OnHostMaintenance         string          `json:"onHostMaintenance,omitempty"`
	Preemptible               bool            `json:"preemptible"`
	ProvisioningModel         string          `json:"provisioningModel,omitempty"`
	InstanceTerminationAction string          `json:"instanceTerminationAction,omitempty"`
	OnInstanceStopAction      json.RawMessage `json:"onInstanceStopAction,omitempty"`
	NodeAffinities            json.RawMessage `json:"nodeAffinities,omitempty"`
	MinNodeCpus               json.RawMessage `json:"minNodeCpus,omitempty"`
	LocationHint              string          `json:"locationHint,omitempty"`
	LocalSsdRecoveryTimeout   json.RawMessage `json:"localSsdRecoveryTimeout,omitempty"`
	MaxRunDuration            json.RawMessage `json:"maxRunDuration,omitempty"`
	TerminationTime           string          `json:"terminationTime,omitempty"`
}

// GCPShieldedConfig is the shieldedInstanceConfig of an instance.
type GCPShieldedConfig struct {
	EnableSecureBoot          *bool `json:"enableSecureBoot,omitempty"`
	EnableVtpm                *bool `json:"enableVtpm,omitempty"`
	EnableIntegrityMonitoring *bool `json:"enableIntegrityMonitoring,omitempty"`
}

// GCPNICSettings is what an instance keeps of its network interface besides
// the network and the address.
type GCPNICSettings struct {
	AliasIPRanges json.RawMessage `json:"aliasIpRanges,omitempty"`
	StackType     string          `json:"stackType,omitempty"`
}

// The tags that hold the parts of a resource the portable driver has no field for.
const (
	GCPZoneTag               = "cloudemu:gcp:zone"
	GCPDisksTag              = "cloudemu:gcp:disks"
	GCPAccessConfigsTag      = "cloudemu:gcp:accessconfigs"
	GCPDeletionProtectionTag = "cloudemu:gcp:deletionprotection"
	GCPSchedulingTag         = "cloudemu:gcp:scheduling"
	GCPShieldedTag           = "cloudemu:gcp:shielded"
	GCPNICTag                = "cloudemu:gcp:nic"

	GCPDiskSourceImageTag    = "cloudemu:gcpDiskSourceImage"
	GCPDiskSourceSnapshotTag = "cloudemu:gcpDiskSourceSnapshot"
	GCPDiskDescriptionTag    = "cloudemu:gcpDiskDescription"

	GCPImageNameTag           = "cloudemu:gcpImageName"
	GCPImageSourceTypeTag     = "cloudemu:gcpImageSourceType"
	GCPImageSourceDiskTag     = "cloudemu:gcpImageSourceDisk"
	GCPImageSourceSnapshotTag = "cloudemu:gcpImageSourceSnapshot"
	GCPImageDiskSizeGbTag     = "cloudemu:gcpImageDiskSizeGb"
	GCPImageDescriptionTag    = "cloudemu:gcpImageDescription"

	GCPSnapshotSourceDiskTag = "cloudemu:gcpSnapshotSourceDisk"
)

// Values of a scheduling block.
const (
	GCPMaintenanceMigrate   = "MIGRATE"
	GCPMaintenanceTerminate = "TERMINATE"
	GCPProvisioningStandard = "STANDARD"
	GCPProvisioningSpot     = "SPOT"
)

func decodeGCPTag[T any](tags map[string]string, key string) (T, bool) {
	var v, none T

	raw := tags[key]
	if raw == "" || json.Unmarshal([]byte(raw), &v) != nil {
		return none, false
	}

	return v, true
}

// GCPDisksOf returns the disks in the tags of an instance.
func GCPDisksOf(tags map[string]string) []GCPAttachedDisk {
	disks, _ := decodeGCPTag[[]GCPAttachedDisk](tags, GCPDisksTag)

	for i := range disks {
		d := &disks[i]
		d.Type = cmp.Or(d.Type, "PERSISTENT")
		d.Mode = cmp.Or(d.Mode, "READ_WRITE")
		d.Interface = cmp.Or(d.Interface, "SCSI")
	}

	return disks
}

// GCPAccessConfigsOf returns the access configs in the tags of an instance.
func GCPAccessConfigsOf(tags map[string]string) []GCPAccessConfig {
	acs, _ := decodeGCPTag[[]GCPAccessConfig](tags, GCPAccessConfigsTag)
	return acs
}

// GCPNICSettingsOf returns the interface settings in the tags of an instance.
func GCPNICSettingsOf(tags map[string]string) GCPNICSettings {
	nic, _ := decodeGCPTag[GCPNICSettings](tags, GCPNICTag)
	nic.StackType = cmp.Or(nic.StackType, "IPV4_ONLY")

	return nic
}

// GCPSchedulingOf returns the scheduling block in the tags of an instance. One
// made without a block is a regular instance.
func GCPSchedulingOf(tags map[string]string) *GCPScheduling {
	if s, ok := decodeGCPTag[GCPScheduling](tags, GCPSchedulingTag); ok {
		return &s
	}

	restart := true

	return &GCPScheduling{
		AutomaticRestart: &restart, OnHostMaintenance: GCPMaintenanceMigrate, ProvisioningModel: GCPProvisioningStandard,
	}
}

// GCPShieldedConfigOf returns the shielded config in the tags of an instance.
func GCPShieldedConfigOf(tags map[string]string) *GCPShieldedConfig {
	c, _ := decodeGCPTag[GCPShieldedConfig](tags, GCPShieldedTag)
	return c.WithDefaults()
}

// WithDefaults fills the unset fields of c: no secure boot, the vTPM and the
// integrity monitoring on.
func (c *GCPShieldedConfig) WithDefaults() *GCPShieldedConfig {
	off, on := false, true

	return c.Over(&GCPShieldedConfig{EnableSecureBoot: &off, EnableVtpm: &on, EnableIntegrityMonitoring: &on})
}

// Over returns base with the fields that c sets.
func (c *GCPShieldedConfig) Over(base *GCPShieldedConfig) *GCPShieldedConfig {
	out := *base
	if c == nil {
		return &out
	}

	out.EnableSecureBoot = cmp.Or(c.EnableSecureBoot, base.EnableSecureBoot)
	out.EnableVtpm = cmp.Or(c.EnableVtpm, base.EnableVtpm)
	out.EnableIntegrityMonitoring = cmp.Or(c.EnableIntegrityMonitoring, base.EnableIntegrityMonitoring)

	return &out
}
