// Package driver defines the interface for compute service implementations.
package driver

import (
	"context"
	"time"
)

// InstanceConfig describes a virtual machine instance to create.
type InstanceConfig struct {
	ImageID        string
	InstanceType   string
	Tags           map[string]string
	SubnetID       string
	SecurityGroups []string
	KeyName        string
	UserData       string
	// Managed marks the instance as a service-provider-managed resource at
	// launch time. Principal names the managing service provider.
	Managed   bool
	Principal string
	// OSType ("Linux"/"Windows"), Priority ("Spot"/"Regular"), and LicenseType
	// (hybrid-benefit marker) are cost inputs a discoverer prices on; carried
	// through to the Instance so Resource Graph / discovery can echo them. Zones
	// are the availability zones the instance is placed in.
	OSType      string
	Priority    string
	LicenseType string
	Zones       []string
	// Region is the location the instance is launched in (Azure location, e.g.
	// "eastus"); empty falls back to the emulator's default region. ResourceGroup
	// is the Azure resource group the instance belongs to; empty for providers
	// with no such concept. Both are carried through so cross-service discovery
	// (Resource Graph) reports the instance's real location and resource group
	// rather than the emulator defaults.
	Region        string
	ResourceGroup string
	// ClientToken provides idempotency for RunInstances (AWS): a retry with the
	// same case-sensitive token returns the already-launched instances instead
	// of provisioning new ones. Empty disables dedup. Ignored by Azure/GCP.
	ClientToken string
	// IamInstanceProfileARN / IamInstanceProfileName reference the IAM instance
	// profile to attach at launch (AWS RunInstances IamInstanceProfile.Arn /
	// .Name). Callers supply one or the other; the AWS provider resolves the
	// reference to the profile's ARN and ID. Ignored by Azure/GCP.
	IamInstanceProfileARN  string
	IamInstanceProfileName string
	// DisableAPITermination launches the instance with termination protection
	// (AWS). Ignored by Azure/GCP.
	DisableAPITermination bool
	// LaunchTemplateID and LaunchTemplateVersion name the launch template the
	// values come from (AWS). The instance gets them as aws:ec2launchtemplate tags.
	LaunchTemplateID      string
	LaunchTemplateVersion string
	// MinCount is the least number of instances the caller takes (AWS). Zero is
	// the count of the call.
	MinCount int
	// TagSpecifications are the tags by resource type, in the order given (AWS).
	// A launch template shows them all, with the ones of the instance, which
	// Tags holds too. A launch gives the volumes theirs.
	TagSpecifications []TagSpecification
	// Identity is the ARM managed-identity block to attach at launch (Azure
	// VM identity.type / identity.userAssignedIdentities), when set. Only
	// Type and UserAssigned (the caller-supplied identity resource IDs) are
	// meaningful on input; PrincipalID/TenantID/ClientID are provider-
	// synthesized output, ignored here. Ignored by AWS/GCP.
	Identity *ManagedIdentity
	// Plan is the ARM marketplace purchase plan to record on the VM at launch
	// (Azure VirtualMachine.plan), when the image is a third-party marketplace
	// offering. Carried through to the Instance so GET/List echo it. Immutable
	// after create. Ignored by AWS/GCP.
	Plan *MarketplacePlan
	// ComputerName and AdminUsername are the Azure osProfile values fixed when
	// the VM is created. A later PATCH that sends a different value is refused.
	// Ignored by AWS/GCP.
	ComputerName  string
	AdminUsername string
	// NetworkInterfaces are the NICs referenced by the VM's
	// networkProfile.networkInterfaces (Azure), resolved from each entry's ARM
	// resource id down to the (resourceGroup, name) pair the networking mock
	// is keyed by. The provider attaches each one to the launched instance,
	// setting the NIC's properties.virtualMachine back-reference. Ignored by
	// AWS/GCP.
	NetworkInterfaces []AzureNICRef
	// PrivateIP is an explicit private IPv4 address to assign to the launched
	// instance's primary NIC. Empty leaves allocation to the provider. Used by
	// GCP, where the wire layer either honors the client's networkIP or picks an
	// address from the referenced subnetwork's CIDR before launch. Ignored by
	// AWS/Azure.
	PrivateIP string
	// BlockDeviceMappings are the client-supplied boot/data disk requests carried
	// on create (AWS RunInstances BlockDeviceMapping.N, GCP disks[] with
	// initializeParams, Azure storageProfile.osDisk + dataDisks). The provider
	// materializes a real backing volume resource for each one, attached to the
	// launched instance. Provider-neutral and additive: a caller that leaves it
	// nil (as Azure/GCP do today) keeps the pre-existing behavior: the AWS
	// provider then synthesizes a single default root volume.
	BlockDeviceMappings []BlockDeviceMapping
	// NetworkInterfaceIDs are the ids of the network interfaces to attach
	// (Azure), used when NetworkInterfaces is empty. The provider refuses one
	// that does not exist. Ignored by AWS/GCP.
	NetworkInterfaceIDs []string
	// NetworkID and SubnetworkID name the network and subnetwork the instance
	// attaches to (GCP): a URL, a path or a bare name. Either follows from the
	// other, and with neither the instance attaches to the network "default".
	// SubnetID also names the subnetwork. Ignored by AWS/Azure.
	NetworkID    string
	SubnetworkID string
	// NetworkTags are the tags firewall rules and routes select the instance by
	// (GCP). ServiceAccounts are the emails of its service accounts and
	// ServiceAccountScopes the OAuth scopes they get. Ignored by AWS/Azure.
	NetworkTags          []string
	ServiceAccounts      []string
	ServiceAccountScopes []string
}

// TagSpecification holds the tags for one type of resource, such as "volume".
type TagSpecification struct {
	ResourceType string
	Tags         map[string]string
}

// BlockDeviceMapping is one client-supplied block/boot disk request on instance
// create. It is provider-neutral: AWS maps it from RunInstances
// BlockDeviceMapping.N, and it is the shared carrier the GCP boot-disk / Azure
// OS-disk work builds on. The provider materializes a real volume resource per
// mapping, attached to the launched instance at DeviceName.
type BlockDeviceMapping struct {
	// DeviceName is the device the volume attaches at (e.g. "/dev/sda1").
	DeviceName string
	// Boot marks the instance's root/boot device. Exactly one mapping is the
	// boot device; the provider synthesizes a default root when none is Boot.
	Boot bool
	// AutoDelete requests that the volume be deleted when the instance is
	// terminated/deleted (AWS DeleteOnTermination, GCP autoDelete, Azure
	// deleteOption=="Delete"). It is carried onto the materialized volume's
	// VolumeInfo.DeleteOnTermination.
	AutoDelete bool
	// Size is the volume size in GiB (0 = provider default).
	Size int
	// Type is the volume/disk type (e.g. "gp3"; empty = provider default).
	Type string
}

// AzureNICRef identifies a Network Interface (Microsoft.Network/networkInterfaces)
// by its (resourceGroup, name) pair, as resolved from the ARM resource id
// referenced in networkProfile.networkInterfaces. Azure-only.
type AzureNICRef struct {
	ResourceGroup string
	Name          string
}

// IamInstanceProfile is the IAM instance profile association reported on an EC2
// instance (arn + id), matching the EC2 IamInstanceProfile response element.
type IamInstanceProfile struct {
	ARN string
	ID  string
}

// ManagedIdentity models an Azure VM managed-identity block: system-assigned
// and/or user-assigned identity configuration. Ignored by AWS/GCP.
type ManagedIdentity struct {
	// Type is one of "None", "SystemAssigned", "UserAssigned",
	// "SystemAssigned,UserAssigned".
	Type string
	// PrincipalID/TenantID are synthesized for a system-assigned identity
	// (empty otherwise or on input).
	PrincipalID string
	TenantID    string
	// UserAssigned holds the attached user-assigned identities, keyed by
	// their full ARM resource ID. On input, only the key (the identity to
	// attach) matters; the provider fills in each entry's synthesized
	// PrincipalID/ClientID for output.
	UserAssigned map[string]UserAssignedIdentity
}

// UserAssignedIdentity is one entry of ManagedIdentity.UserAssigned: the
// synthesized principal/client id pair Azure reports for an attached
// user-assigned identity.
type UserAssignedIdentity struct {
	PrincipalID string
	ClientID    string
}

// Instance describes a running virtual machine.
type Instance struct {
	ID             string
	ImageID        string
	InstanceType   string
	State          string
	PrivateIP      string
	PublicIP       string
	SubnetID       string
	VPCID          string
	SecurityGroups []string
	Tags           map[string]string
	LaunchTime     string
	// OSType is the guest OS family ("Linux"/"Windows"), when known.
	OSType string
	// Priority is the provisioning priority ("Spot"/"Regular"), when known;
	// used by cost consumers to price interruptible instances.
	Priority string
	// LicenseType is a bring-your-own-license / hybrid-benefit marker
	// ("Windows_Server"/"RHEL_BYOS"), when set.
	LicenseType string
	// OCPUs and MemoryInGBs are the size of the instance (OCI, where a flexible
	// shape does not fix it). Zero when the instance type says it all.
	OCPUs       float64
	MemoryInGBs float64
	// Zones are the availability zones the instance occupies, when known.
	Zones []string
	// NetworkInterfaceIDs are the ids of the attached network interfaces (Azure).
	NetworkInterfaceIDs []string
	// NetworkID and SubnetworkID are the paths of the network and subnetwork the
	// instance is in, relative to the Compute Engine API (GCP).
	NetworkID    string
	SubnetworkID string
	// NetworkTags, ServiceAccounts and ServiceAccountScopes are as in
	// InstanceConfig (GCP).
	NetworkTags          []string
	ServiceAccounts      []string
	ServiceAccountScopes []string
	// Region / ResourceGroup echo where the instance lives (Azure location and
	// resource group), when known; empty falls back to the emulator defaults.
	Region        string
	ResourceGroup string
	// ReservationID groups instances launched by one RunInstances call under a
	// shared AWS reservation (r-xxxx). Empty for providers with no reservation
	// concept; the wire layer then falls back to a per-instance reservation.
	ReservationID string
	// KeyName is the key pair the instance was launched with (AWS), when set.
	KeyName string
	// Monitoring is the CloudWatch detailed-monitoring state
	// ("disabled"/"enabled"), when known (AWS). Empty renders as "disabled".
	Monitoring string
	// PowerState is the Azure power state ("running"/"stopped"/"deallocated"/
	// "starting"/"stopping"/"deallocating"), when known. It distinguishes a
	// PowerOff'd VM (stopped, still allocated) from a Deallocated one, a
	// distinction the lifecycle State field cannot carry. Empty for AWS/GCP.
	PowerState string
	// Generalized is true once the VM has been generalized (Azure Generalize
	// action): its OS-specific state has been removed so it can be captured
	// into a reusable image. Empty/false for AWS/GCP and for un-generalized
	// Azure VMs.
	Generalized bool
	// Operator carries service-provider managed-resource metadata. It is nil
	// for ordinary (unmanaged) instances.
	Operator *OperatorInfo
	// MetadataOptions is the instance's IMDS configuration (AWS). The zero value
	// means "not set"; the wire layer fills in EC2 defaults when rendering.
	MetadataOptions MetadataOptions
	// IamInstanceProfile is the IAM instance profile attached to the instance
	// (AWS), nil when none is attached.
	IamInstanceProfile *IamInstanceProfile
	// Identity is the resolved managed-identity block (Azure), nil when no
	// identity is attached (identity.type "None" or unset).
	Identity *ManagedIdentity
	// Plan is the marketplace purchase plan the VM was created from (Azure
	// VirtualMachine.plan), nil for a VM from a first-party image and for
	// AWS/GCP.
	Plan *MarketplacePlan
}

// MarketplacePlan is the ARM VirtualMachine.plan block: the marketplace
// purchase plan for a third-party (BYOL / paid marketplace) image. It is a
// top-level sibling of properties on the VM resource, immutable after create.
// Azure-only; nil for AWS/GCP and for VMs launched from first-party (Azure)
// images.
type MarketplacePlan struct {
	Name          string
	Publisher     string
	Product       string
	PromotionCode string
}

// MetadataOptions is an instance's IMDS (instance metadata service)
// configuration, set at launch and changed by ModifyInstanceMetadataOptions.
type MetadataOptions struct {
	State                   string // "applied", "pending"
	HTTPTokens              string // "optional" (IMDSv1+v2), "required" (IMDSv2-only)
	HTTPPutResponseHopLimit int
	HTTPEndpoint            string // "enabled", "disabled"
	HTTPProtocolIPv6        string // "enabled", "disabled"
	InstanceMetadataTags    string // "enabled", "disabled"
}

// OperatorInfo describes the service-provider ownership of a managed resource.
type OperatorInfo struct {
	// Managed is true when the resource is managed by a service provider.
	Managed bool
	// Principal is the service provider managing the resource (set when Managed).
	Principal string
	// HiddenByDefault is true when the account's managed-resource-visibility
	// setting hides this resource from describe calls by default.
	HiddenByDefault bool
}

// DescribeInstancesOptions carries optional flags for DescribeInstances.
type DescribeInstancesOptions struct {
	// IncludeManagedResources reveals service-provider-managed instances that
	// would otherwise be hidden by the account's managed-resource-visibility.
	IncludeManagedResources bool
}

// ModifyInstanceInput holds modifiable instance attributes.
type ModifyInstanceInput struct {
	InstanceType string
	Tags         map[string]string
}

// DescribeFilter is a filter for describing instances.
type DescribeFilter struct {
	Name   string
	Values []string
}

// AutoScalingGroupConfig configures an auto-scaling group.
type AutoScalingGroupConfig struct {
	Name              string
	MinSize           int
	MaxSize           int
	DesiredCapacity   int
	InstanceConfig    InstanceConfig
	HealthCheckType   string // "EC2", "ELB"
	HealthCheckGrace  int    // seconds
	Tags              map[string]string
	AvailabilityZones []string
	// LaunchSource records how the group launches instances (AWS). Exactly one of
	// LaunchConfigurationName or the LaunchTemplate trio is set; both empty means
	// the group was created from an existing instance or a mixed-instances policy.
	LaunchConfigurationName string
	LaunchTemplateName      string
	LaunchTemplateID        string
	LaunchTemplateVersion   string
	// InstanceID and MixedInstancesPolicy say that the request named one of
	// these as its launch source (AWS).
	InstanceID           string
	MixedInstancesPolicy bool
	// RequireLaunchSource refuses a group that names none of the launch sources
	// above, as the AWS API does. A Go caller that gives InstanceConfig leaves
	// it false.
	RequireLaunchSource bool
}

// AutoScalingGroup describes an auto-scaling group.
type AutoScalingGroup struct {
	Name              string
	MinSize           int
	MaxSize           int
	DesiredCapacity   int
	CurrentSize       int
	InstanceIDs       []string
	Status            string
	HealthCheckType   string
	CreatedAt         string
	Tags              map[string]string
	AvailabilityZones []string
	// LaunchSource echoes the group's launch source set at create time (AWS).
	LaunchConfigurationName string
	LaunchTemplateName      string
	LaunchTemplateID        string
	LaunchTemplateVersion   string
}

// ScalingPolicy defines when to scale.
type ScalingPolicy struct {
	Name              string
	AutoScalingGroup  string
	PolicyType        string // "SimpleScaling", "TargetTracking", "StepScaling"
	AdjustmentType    string // "ChangeInCapacity", "ExactCapacity", "PercentChangeInCapacity"
	ScalingAdjustment int
	Cooldown          int     // seconds
	TargetValue       float64 // for TargetTracking
	MetricName        string  // for TargetTracking
}

// SpotInstanceRequest describes a spot/preemptible instance request.
type SpotInstanceRequest struct {
	ID             string
	InstanceConfig InstanceConfig
	MaxPrice       float64
	Status         string // "open", "active", "closed", "canceled"
	InstanceID     string
	CreatedAt      string
	Type           string // "one-time", "persistent"
}

// SpotRequestConfig configures a spot instance request.
type SpotRequestConfig struct {
	InstanceConfig InstanceConfig
	MaxPrice       float64
	Count          int
	Type           string // "one-time", "persistent"
}

// LaunchTemplate describes a launch template.
type LaunchTemplate struct {
	ID             string
	Name           string
	Version        int
	InstanceConfig InstanceConfig
	CreatedAt      string
	// DefaultVersion is the version number RunInstances uses when no version is
	// named (AWS defaultVersionNumber). LatestVersion is the highest version
	// number created so far (AWS latestVersionNumber). CreatedBy is the ARN of
	// the principal that created the template. Tags are the template-level
	// resource tags. These are populated by AWS EC2; providers with no launch
	// template versioning leave them zero.
	DefaultVersion int
	LatestVersion  int
	CreatedBy      string
	Tags           map[string]string
}

// LaunchTemplateConfig configures a launch template.
type LaunchTemplateConfig struct {
	Name           string
	InstanceConfig InstanceConfig
	// Tags are template-level resource tags (AWS TagSpecification on the
	// launch-template resource). VersionDescription annotates the initial (v1)
	// version. Both are AWS-specific and ignored by providers without launch
	// template versioning.
	Tags               map[string]string
	VersionDescription string
}

// LaunchTemplateVersion is one immutable version of a launch template (AWS EC2).
// Versions are numbered sequentially per template starting at 1.
type LaunchTemplateVersion struct {
	LaunchTemplateID   string
	LaunchTemplateName string
	VersionNumber      int
	DefaultVersion     bool
	CreatedBy          string
	CreateTime         string
	VersionDescription string
	InstanceConfig     InstanceConfig
}

// CreateLaunchTemplateVersionInput carries the parameters for
// CreateLaunchTemplateVersion. Exactly one of Name/ID identifies the template.
// When SourceVersion is set the new version inherits that version's parameters,
// with the non-zero fields of InstanceConfig overlaid on top.
type CreateLaunchTemplateVersionInput struct {
	Name               string
	ID                 string
	SourceVersion      string
	VersionDescription string
	InstanceConfig     InstanceConfig
}

// DescribeLaunchTemplateVersionsInput carries the filters for
// DescribeLaunchTemplateVersions. Exactly one of Name/ID identifies the
// template. Versions is an explicit version-number list (also accepting the
// "$Latest"/"$Default" tokens); MinVersion/MaxVersion bound the range. Paging
// (MaxResults/NextToken) is applied by the wire layer.
type DescribeLaunchTemplateVersionsInput struct {
	Name       string
	ID         string
	Versions   []string
	MinVersion string
	MaxVersion string
}

// LaunchTemplateVersioner is an AWS-only optional capability implementing launch
// template versioning. Only the EC2 provider implements it; the wire handler
// type-asserts for it, so providers without versioning (Azure, GCP) are
// unaffected.
type LaunchTemplateVersioner interface {
	// CreateLaunchTemplateVersion appends a new immutable version to a template.
	CreateLaunchTemplateVersion(ctx context.Context, input CreateLaunchTemplateVersionInput) (*LaunchTemplateVersion, error)
	// DescribeLaunchTemplateVersions returns a template's versions (filtered,
	// sorted ascending by version number).
	DescribeLaunchTemplateVersions(ctx context.Context, input DescribeLaunchTemplateVersionsInput) ([]LaunchTemplateVersion, error)
	// GetLaunchTemplateData synthesizes launch-template data from a running
	// instance's configuration.
	GetLaunchTemplateData(ctx context.Context, instanceID string) (*InstanceConfig, error)
}

// LaunchTemplateFinder is an AWS-only optional capability: EC2 names a launch
// template by its id as well as by its name. An id no template has is NotFound.
type LaunchTemplateFinder interface {
	LaunchTemplateByID(ctx context.Context, id string) (*LaunchTemplate, error)
}

// ModifyLaunchTemplateInput carries the parameters for ModifyLaunchTemplate.
// Exactly one of Name/ID identifies the template; DefaultVersion is the version
// number (or "$Latest"/"$Default") to promote to the template's default.
type ModifyLaunchTemplateInput struct {
	Name           string
	ID             string
	DefaultVersion string
}

// LaunchTemplateModifier is an AWS-only optional capability implementing
// ModifyLaunchTemplate (promoting a template version to the default). Only the
// EC2 provider implements it; the wire handler type-asserts for it, so
// providers without launch templates (Azure, GCP) are unaffected.
type LaunchTemplateModifier interface {
	ModifyLaunchTemplate(ctx context.Context, input ModifyLaunchTemplateInput) (*LaunchTemplate, error)
}

// VolumeConfig describes a volume to create.
type VolumeConfig struct {
	Size             int
	VolumeType       string
	AvailabilityZone string
	Tags             map[string]string
	// IOPS / Throughput are the provisioned performance for io2/gp3 and Azure
	// Premium SSD v2 / Ultra disks: cost inputs a discoverer prices on. Zero
	// means unset (the volume then reports 0, omitted downstream).
	IOPS       int
	Throughput int
	// Tier is the performance tier (Azure P10/P4, or a storage tier name),
	// echoed as properties.tier / sku.tier for cost tiering.
	Tier string
	// Encrypted requests an encrypted volume (AWS EBS). Echoed back so
	// Terraform's aws_ebs_volume does not see perpetual drift.
	Encrypted bool
	// SnapshotID is the source snapshot the volume is restored from, when set.
	SnapshotID string
	// KmsKeyID is the KMS key protecting the volume's encryption key, when set.
	KmsKeyID string
	// Location is the Azure region the managed disk is created in (ARM disk
	// top-level "location"), persisted so Get/List report where it lives.
	// Empty for AWS/GCP, which locate volumes by AvailabilityZone.
	Location string
	// AzureCreation is the creationData of an ARM disk. Nil creates or updates
	// the disk from the fields above alone.
	AzureCreation *AzureDiskCreation
}

// VolumeInfo describes a block storage volume.
type VolumeInfo struct {
	ID               string
	Size             int
	VolumeType       string
	State            string // "available", "in-use"
	AvailabilityZone string
	AttachedTo       string
	Device           string
	CreatedAt        string
	Tags             map[string]string
	// DeleteOnTermination is the attachment-scoped auto-delete flag: when the
	// volume is attached and this is true, terminating the owning instance
	// deletes the volume rather than detaching it (AWS root volume defaults
	// true; GCP autoDelete; Azure deleteOption=="Delete"). It has meaning only
	// while AttachedTo is set and is cleared on detach. Zero value (false)
	// preserves the pre-existing detach-on-terminate behavior for providers that
	// do not yet set it.
	DeleteOnTermination bool
	// IOPS is the provisioned IOPS (io2/gp3, Premium/Ultra disks), when set.
	IOPS int
	// Throughput is the provisioned throughput in MB/s, when set.
	Throughput int
	// Tier is the performance tier (e.g. Azure P10/P4), when set.
	Tier string
	// Encrypted indicates the volume is encrypted (AWS EBS).
	Encrypted bool
	// SnapshotID is the source snapshot the volume was restored from, when set.
	SnapshotID string
	// KmsKeyID is the KMS key protecting the volume's encryption key, when set.
	KmsKeyID string
	// Location is the Azure region the managed disk was created in (ARM disk
	// top-level "location"). Empty for AWS/GCP.
	Location string
}

// SnapshotConfig describes a snapshot to create.
type SnapshotConfig struct {
	VolumeID    string
	Description string
	Tags        map[string]string
}

// SnapshotInfo describes a volume snapshot.
type SnapshotInfo struct {
	ID          string
	VolumeID    string
	State       string // "completed", "pending"
	Description string
	Size        int
	CreatedAt   string
	Tags        map[string]string
	// OwnerID is the account that owns the snapshot (AWS ownerId).
	OwnerID string
	// Progress is the completion percentage (e.g. "100%"), for waiters.
	Progress string
	// Encrypted indicates the snapshot is encrypted.
	Encrypted bool
	// CreateVolumePermissions holds the createVolumePermission attribute set by
	// ModifySnapshotAttribute (snapshot sharing). Empty means private.
	CreateVolumePermissions []SnapshotCreateVolumePermission
}

// SnapshotCreateVolumePermission is one createVolumePermission grant: either a
// Group ("all" for public) or a specific UserID (account id).
type SnapshotCreateVolumePermission struct {
	Group  string
	UserID string
}

// ModifySnapshotAttributeInput describes an AWS EC2 ModifySnapshotAttribute
// request for the createVolumePermission attribute. OperationType is "add" or
// "remove"; Groups and UserIDs are the grants added or removed.
type ModifySnapshotAttributeInput struct {
	SnapshotID    string
	OperationType string
	Groups        []string
	UserIDs       []string
}

// ImageConfig describes a machine image to create.
type ImageConfig struct {
	InstanceID  string
	Name        string
	Description string
	Tags        map[string]string
	// OSDiskID is the source OS managed-disk ID an image is created from
	// directly (Azure managed-image-from-disk), an alternative to InstanceID /
	// VM capture. Exactly one of InstanceID or OSDiskID is set.
	OSDiskID string
	// OSType is the guest OS family ("Linux"/"Windows") recorded on the image's
	// OS disk when it is built from a disk (VM capture derives it from the VM).
	OSType string
	// OSState is the image OS state ("Generalized"/"Specialized") for a
	// disk-sourced image.
	OSState string
	// DiskSizeGB is the source OS disk size captured onto a disk-sourced image.
	DiskSizeGB int
}

// ImageInfo describes a machine image.
type ImageInfo struct {
	ID          string
	Name        string
	State       string // "available", "deregistered"
	Description string
	CreatedAt   string
	Tags        map[string]string
	// OwnerID is the account that owns the image (AWS imageOwnerId).
	OwnerID string
	// Architecture is the CPU architecture (e.g. "x86_64", "arm64").
	Architecture string
	// RootDeviceType is "ebs" or "instance-store".
	RootDeviceType string
	// RootDeviceName is the root device (e.g. "/dev/sda1").
	RootDeviceName string
	// VirtualizationType is "hvm" or "paravirtual".
	VirtualizationType string
	// Hypervisor is "xen" or "ovm".
	Hypervisor string
	// ImageType is "machine", "kernel", or "ramdisk".
	ImageType string
	// PlatformDetails is the billing platform detail (e.g. "Linux/UNIX").
	PlatformDetails string
	// BlockDeviceMappings are the image's block device mappings.
	BlockDeviceMappings []ImageBlockDeviceMapping
	// LaunchPermissions holds the launchPermission attribute set by
	// ModifyImageAttribute (AMI sharing). Empty means private.
	LaunchPermissions []ImageLaunchPermission
	// OSDiskID is the source OS managed-disk ID an Azure image was created from
	// directly (managed-image-from-disk). Empty for VM-captured images. The
	// json tags on these Azure-only fields keep VM-captured images byte-stable
	// in snapshots (zero values are omitted).
	OSDiskID string `json:"osDiskId,omitempty"`
	// OSType is the guest OS family recorded on a disk-sourced image's OS disk.
	OSType string `json:"osType,omitempty"`
	// OSState is the OS state ("Generalized"/"Specialized") of a disk-sourced image.
	OSState string `json:"osState,omitempty"`
	// DiskSizeGB is the OS disk size captured onto a disk-sourced image.
	DiskSizeGB int `json:"diskSizeGB,omitempty"`
}

// ImageLaunchPermission is one launchPermission grant on an AMI: either a Group
// ("all" for public) or a specific UserID (account id).
type ImageLaunchPermission struct {
	Group  string
	UserID string
}

// CopyImageInput describes an AWS EC2 CopyImage request. SourceRegion is
// required by the API but ignored by the single-region emulator.
type CopyImageInput struct {
	SourceRegion  string
	SourceImageID string
	Name          string
	Description   string
	Tags          map[string]string
}

// ModifyImageAttributeInput describes an AWS EC2 ModifyImageAttribute request
// for the launchPermission attribute. OperationType is "add" or "remove".
type ModifyImageAttributeInput struct {
	ImageID       string
	OperationType string
	Groups        []string
	UserIDs       []string
}

// ImageBlockDeviceMapping is one entry in an image's block device mapping set.
type ImageBlockDeviceMapping struct {
	DeviceName          string
	SnapshotID          string
	VolumeSize          int
	VolumeType          string
	DeleteOnTermination bool
}

// KeyPairConfig describes a key pair to create.
type KeyPairConfig struct {
	Name    string
	KeyType string // "rsa" or "ed25519"
	Tags    map[string]string
}

// KeyPairInfo describes a key pair.
type KeyPairInfo struct {
	ID          string
	Name        string
	Fingerprint string
	KeyType     string
	PublicKey   string
	PrivateKey  string // only returned on create
	CreatedAt   string
	Tags        map[string]string
}

// Compute is the interface that compute provider implementations must satisfy.
//
//cloudemu:primary
type Compute interface {
	RunInstances(ctx context.Context, config InstanceConfig, count int) ([]Instance, error)
	StartInstances(ctx context.Context, instanceIDs []string) error
	StopInstances(ctx context.Context, instanceIDs []string) error
	RebootInstances(ctx context.Context, instanceIDs []string) error
	TerminateInstances(ctx context.Context, instanceIDs []string) error
	DescribeInstances(
		ctx context.Context, instanceIDs []string, filters []DescribeFilter, opts ...DescribeInstancesOptions,
	) ([]Instance, error)
	ModifyInstance(ctx context.Context, instanceID string, input ModifyInstanceInput) error

	// Auto-Scaling Groups
	CreateAutoScalingGroup(ctx context.Context, config AutoScalingGroupConfig) (*AutoScalingGroup, error)
	DeleteAutoScalingGroup(ctx context.Context, name string, forceDelete bool) error
	GetAutoScalingGroup(ctx context.Context, name string) (*AutoScalingGroup, error)
	ListAutoScalingGroups(ctx context.Context) ([]AutoScalingGroup, error)
	UpdateAutoScalingGroup(ctx context.Context, name string, desired, minSize, maxSize int) error
	SetDesiredCapacity(ctx context.Context, name string, desired int) error

	// Scaling Policies
	PutScalingPolicy(ctx context.Context, policy ScalingPolicy) error
	DeleteScalingPolicy(ctx context.Context, asgName, policyName string) error
	ExecuteScalingPolicy(ctx context.Context, asgName, policyName string) error

	// Spot/Preemptible Instances
	RequestSpotInstances(ctx context.Context, config SpotRequestConfig) ([]SpotInstanceRequest, error)
	CancelSpotRequests(ctx context.Context, requestIDs []string) error
	DescribeSpotRequests(ctx context.Context, requestIDs []string) ([]SpotInstanceRequest, error)

	// Launch Templates
	CreateLaunchTemplate(ctx context.Context, config LaunchTemplateConfig) (*LaunchTemplate, error)
	DeleteLaunchTemplate(ctx context.Context, name string) error
	GetLaunchTemplate(ctx context.Context, name string) (*LaunchTemplate, error)
	ListLaunchTemplates(ctx context.Context) ([]LaunchTemplate, error)

	// Volumes
	CreateVolume(ctx context.Context, config VolumeConfig) (*VolumeInfo, error)
	DeleteVolume(ctx context.Context, id string) error
	DescribeVolumes(ctx context.Context, ids []string) ([]VolumeInfo, error)
	AttachVolume(ctx context.Context, volumeID, instanceID, device string) error
	// DetachVolume detaches a volume. When instanceID or device is non-empty it
	// must match the volume's current attachment (real EC2 answers
	// InvalidAttachment.NotFound on a mismatch); empty values detach by volume.
	DetachVolume(ctx context.Context, volumeID, instanceID, device string) error

	// Snapshots
	CreateSnapshot(ctx context.Context, config SnapshotConfig) (*SnapshotInfo, error)
	DeleteSnapshot(ctx context.Context, id string) error
	DescribeSnapshots(ctx context.Context, ids []string) ([]SnapshotInfo, error)

	// Images
	CreateImage(ctx context.Context, config ImageConfig) (*ImageInfo, error)
	DeregisterImage(ctx context.Context, id string) error
	DescribeImages(ctx context.Context, ids []string) ([]ImageInfo, error)

	// Key Pairs
	CreateKeyPair(ctx context.Context, config KeyPairConfig) (*KeyPairInfo, error)
	DeleteKeyPair(ctx context.Context, name string) error
	DescribeKeyPairs(ctx context.Context, names []string) ([]KeyPairInfo, error)
}

// InstanceMetadataModifier is an optional AWS-only capability for
// ec2:ModifyInstanceMetadataOptions (IMDS settings, e.g. enforcing IMDSv2 via
// HttpTokens=required). A zero-value field in the update means "leave
// unchanged". Discovered by type assertion.
type InstanceMetadataModifier interface {
	ModifyInstanceMetadataOptions(ctx context.Context, instanceID string, update MetadataOptions) (*MetadataOptions, error)
}

// IamInstanceProfileAssociation is one association of an IAM instance profile
// with a running/stopped instance, as reported by the EC2
// Associate/Describe/Replace/DisassociateIamInstanceProfile actions. State is
// one of "associating", "associated", "disassociating", "disassociated".
type IamInstanceProfileAssociation struct {
	AssociationID string
	InstanceID    string
	Profile       *IamInstanceProfile
	State         string
}

// DescribeIamInstanceProfileAssociationsInput filters a
// DescribeIamInstanceProfileAssociations call. Empty slices mean "no filter on
// this field"; an association matches when it satisfies every populated field.
type DescribeIamInstanceProfileAssociationsInput struct {
	AssociationIDs []string
	InstanceIDs    []string
	States         []string
}

// IamInstanceProfileAssociator is an optional AWS-only capability for attaching
// an IAM instance profile to an already-running instance
// (ec2:AssociateIamInstanceProfile and its Describe/Replace/Disassociate
// counterparts), the post-launch equivalent of RunInstances{IamInstanceProfile}.
// Discovered by type assertion. profileARN / profileName carry the
// IamInstanceProfile reference; the implementation resolves it to the profile's
// canonical ARN and ID exactly as launch-time does.
type IamInstanceProfileAssociator interface {
	AssociateIamInstanceProfile(
		ctx context.Context, instanceID, profileARN, profileName string,
	) (*IamInstanceProfileAssociation, error)
	DescribeIamInstanceProfileAssociations(
		ctx context.Context, input DescribeIamInstanceProfileAssociationsInput,
	) ([]IamInstanceProfileAssociation, error)
	ReplaceIamInstanceProfileAssociation(
		ctx context.Context, associationID, profileARN, profileName string,
	) (*IamInstanceProfileAssociation, error)
	DisassociateIamInstanceProfile(
		ctx context.Context, associationID string,
	) (*IamInstanceProfileAssociation, error)
}

// AzureVMDeleter is an optional Azure-only capability that removes VMs
// outright. Azure has no terminated state: a deleted VM is gone, so it must not
// stay listed the way a terminated EC2 instance does. The teardown (disk
// deleteOption cascade, NIC detach, engine deprovision) matches
// TerminateInstances.
type AzureVMDeleter interface {
	DeleteInstances(ctx context.Context, instanceIDs []string) error
}

// AzureCommandOutput is what a run command printed in the guest of a VM.
type AzureCommandOutput struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

// AzurePatchAssessment is the outcome of a patch assessment of a VM.
type AzurePatchAssessment struct {
	InstanceID string    `json:"instanceId"`
	OSType     string    `json:"osType"`
	Started    time.Time `json:"started"`
}

// AzureVMController is an optional Azure-only capability supporting the ARM
// virtualMachines operations that have no AWS/GCP equivalent: the PowerOff vs
// Deallocate distinction (PowerOff stops the guest but keeps the VM allocated;
// Deallocate releases the compute) and the idempotent CreateOrUpdate PUT
// (updating an existing VM's mutable config in place rather than provisioning a
// duplicate). Only the Azure VM mock implements it; the wire handler type-
// asserts for it, so AWS/GCP are unaffected.
type AzureVMController interface {
	// PowerOff stops the guest OS while keeping the VM allocated
	// (PowerState/stopped).
	PowerOff(ctx context.Context, instanceID string) error
	// Deallocate stops the guest and releases the allocated compute
	// (PowerState/deallocated).
	Deallocate(ctx context.Context, instanceID string) error
	// UpdateInstance overwrites the mutable configuration of an existing
	// instance in place (preserving its ID and launch time), for idempotent
	// ARM CreateOrUpdate.
	UpdateInstance(ctx context.Context, instanceID string, cfg InstanceConfig) error
	// PatchInstance applies a merge-patch (ARM PATCH Update / BeginUpdate) to an
	// existing instance: only the fields present in patch are applied. vmSize
	// resizes the VM, tags are MERGED into the existing tag set, and a non-nil
	// identity replaces it, while everything omitted (priority, licenseType,
	// existing tags, …) is left untouched. Unlike UpdateInstance's full cfg
	// replace, this never blanks a field the PATCH body omitted.
	PatchInstance(ctx context.Context, instanceID string, patch AzureVMPatch) error
	// GeneralizeInstance marks an instance as generalized (Azure Generalize
	// action), a precondition for capturing it into a reusable image. It is
	// idempotent: generalizing an already-generalized VM succeeds.
	GeneralizeInstance(ctx context.Context, instanceID string) error
}

// AzureVMPatch carries the mutable fields an ARM PATCH Update may supply. A
// zero/nil field means the PATCH body omitted it and the existing value is
// preserved.
type AzureVMPatch struct {
	// VMSize, when non-empty, resizes the VM (hardwareProfile.vmSize).
	VMSize string
	// Tags, when non-nil, REPLACE the existing tags wholesale: real Azure's VM
	// PATCH tags is a full replace, not a merge, despite PATCH otherwise reading
	// as a merge-patch (a well-documented Azure Compute quirk). A nil map leaves
	// the existing tags untouched.
	Tags map[string]string
	// Identity, when non-nil, replaces the managed identity block.
	Identity *ManagedIdentity
	// ComputerName, when non-nil, is the osProfile.computerName the PATCH sent.
	// A value different from the one fixed at create is refused.
	ComputerName *string
	// AdminUsername, when non-nil, is the osProfile.adminUsername the PATCH sent.
	// A value different from the one fixed at create is refused.
	AdminUsername *string
}

// AzureDiskUpdater is an optional Azure-only capability for an in-place managed
// disk update: ARM Disks CreateOrUpdate on a disk that already exists mutates
// the existing volume by ID rather than delete+recreate, so its ID (and the
// derived uniqueId), CreatedAt (timeCreated), and any live attachment are
// preserved and no duplicate volume is produced. Only the Azure VM mock
// implements it; the disks wire handler type-asserts for it.
type AzureDiskUpdater interface {
	// UpdateVolume mutates the existing volume id in place from cfg (size, sku/
	// type, iops, throughput, tier, tags), preserving the volume's ID,
	// CreatedAt, and current attachment. Returns NotFound when id is unknown.
	UpdateVolume(ctx context.Context, id string, cfg VolumeConfig) (*VolumeInfo, error)
}

// AzureDiskPatch is a partial managed-disk update (ARM Disks Update, the
// PATCH of a DiskUpdate body). A nil field leaves the stored value unchanged.
type AzureDiskPatch struct {
	// Size is the new diskSizeGB. Azure only grows a disk.
	Size *int
	// VolumeType is the new sku.name (storage account type).
	VolumeType *string
	// Tier is the new Premium SSD performance tier (properties.tier, e.g. P30).
	Tier *string
	// IOPS / Throughput are the provisioned diskIOPSReadWrite /
	// diskMBpsReadWrite, settable only on UltraSSD_LRS and PremiumV2_LRS.
	IOPS       *int
	Throughput *int
	// Tags, when non-nil, replaces the tag set wholesale (ARM resource-level
	// PATCH semantics). The tags that record where the disk belongs stay.
	Tags map[string]string
}

// AzureDiskPatcher is an optional Azure-only capability for a partial managed
// disk update. The merge and every Azure rule (grow-only, SKU conversion,
// performance tier, attached-disk and active-SAS restrictions) run inside the
// provider's store lock, so a concurrent attach/detach or another update is
// never overwritten with a stale copy. Only the Azure VM mock implements it.
type AzureDiskPatcher interface {
	// PatchVolume applies patch to the volume id and returns the stored
	// result. NotFound when id is unknown, InvalidArgument for a request Azure
	// rejects with 400, and FailedPrecondition with the ARM code as its reason
	// for a change the state of the disk or its VM does not allow.
	PatchVolume(ctx context.Context, id string, patch AzureDiskPatch) (*VolumeInfo, error)
}

// AzureDiskDeleteOptioner is an optional Azure-only capability that records a
// disk attachment's ARM deleteOption on the attached volume, mapped onto the
// shared VolumeInfo.DeleteOnTermination (deleteOption "Delete" ⟷ true). The
// Azure VM wire handler sets it after attaching each OS / data disk a VM's
// storageProfile references, so VM delete can cascade per real Azure's
// deleteOption: a "Delete" disk is deleted with the VM, a "Detach" disk survives
// (returned to Unattached). deleteOption is attachment-scoped, so DetachVolume
// clears the flag. Only the Azure VM mock implements it; the wire handler
// type-asserts for it, so AWS/GCP are unaffected.
type AzureDiskDeleteOptioner interface {
	// SetDiskDeleteOnTermination records whether the volume is deleted (true) or
	// detached (false) when the VM it is attached to is deleted. Returns NotFound
	// when volumeID is unknown.
	SetDiskDeleteOnTermination(ctx context.Context, volumeID string, deleteOnTermination bool) error
}

// AzureDiskAccessor is an optional Azure-only capability for the managed-disk
// beginGetAccess / endGetAccess actions (DisksClient.BeginGrantAccess /
// BeginRevokeAccess): a time-bounded SAS URI is issued for exporting or
// importing the disk's contents, and later revoked. Only the Azure VM mock
// implements it; the wire handler type-asserts for it, so AWS/GCP are
// unaffected.
type AzureDiskAccessor interface {
	// GrantDiskAccess issues a time-bounded SAS URI granting the requested
	// access level ("Read"/"Write") to the disk for durationSeconds.
	GrantDiskAccess(ctx context.Context, volumeID, access string, durationSeconds int) (string, error)
	// RevokeDiskAccess revokes any SAS access previously granted to the disk.
	RevokeDiskAccess(ctx context.Context, volumeID string) error
}

// AzureSnapshotController is an optional Azure-only capability for the managed
// snapshot PATCH (tags, diskSizeGB) and beginGetAccess / endGetAccess actions.
// Only the Azure VM mock implements it; the snapshots wire handler type-asserts
// for it, so AWS/GCP are unaffected.
type AzureSnapshotController interface {
	// UpdateSnapshot replaces the snapshot's tags when tags is non-nil and grows
	// its size when sizeGB is non-zero. Returns NotFound for an unknown id and
	// InvalidArgument when sizeGB would shrink the snapshot.
	UpdateSnapshot(ctx context.Context, id string, tags map[string]string, sizeGB int) (*SnapshotInfo, error)
	// GrantSnapshotAccess issues a time-bounded SAS URI for the snapshot.
	GrantSnapshotAccess(ctx context.Context, id, access string, durationSeconds int) (string, error)
	// RevokeSnapshotAccess revokes any SAS previously granted on the snapshot.
	RevokeSnapshotAccess(ctx context.Context, id string) error
}

// AzureSSHKeyUpdater is an optional Azure-only capability for the sshPublicKeys
// PATCH Update operation, which updates a key resource's public key and/or tags
// in place. Only the Azure VM mock implements it; the wire handler type-asserts
// for it, so AWS/GCP are unaffected.
type AzureSSHKeyUpdater interface {
	// UpdateKeyPair updates the public key and/or tags of an existing key pair.
	// A nil publicKey / tags leaves that field unchanged; a non-nil tags map
	// replaces the resource's tags.
	UpdateKeyPair(ctx context.Context, name string, publicKey *string, tags map[string]string) (*KeyPairInfo, error)
}

// AzureVMExtension is a Microsoft.Compute/virtualMachines/extensions child.
// Properties holds the ARM properties as sent (publisher, type,
// typeHandlerVersion, settings, ...) minus protectedSettings, which Azure
// accepts on write and never returns.
type AzureVMExtension struct {
	Name       string
	Location   string
	Tags       map[string]string
	Properties map[string]any
}

// AzureVMExtensions is an optional Azure-only capability for VM extensions.
// Extensions belong to a VM: they are deleted with it. Only the Azure VM mock
// implements it; the wire handler type-asserts for it.
type AzureVMExtensions interface {
	// PutVMExtension creates or replaces the extension on the VM, reporting
	// whether it was created. Returns NotFound when the VM does not exist.
	PutVMExtension(ctx context.Context, instanceID string, ext AzureVMExtension) (*AzureVMExtension, bool, error)
	GetVMExtension(ctx context.Context, instanceID, name string) (*AzureVMExtension, error)
	ListVMExtensions(ctx context.Context, instanceID string) ([]AzureVMExtension, error)
	DeleteVMExtension(ctx context.Context, instanceID, name string) error
}

// AzureAvailabilitySet is a Microsoft.Compute/availabilitySets resource.
type AzureAvailabilitySet struct {
	Name                      string
	Subscription              string
	ResourceGroup             string
	Location                  string
	Tags                      map[string]string
	SKUName                   string // "Aligned" (managed disks) or "Classic"
	PlatformFaultDomainCount  int
	PlatformUpdateDomainCount int
	ProximityPlacementGroupID string
}

// AzureAvailabilitySets is an optional Azure-only capability for availability
// sets. Only the Azure VM mock implements it.
type AzureAvailabilitySets interface {
	// PutAvailabilitySet creates or replaces the set. Out-of-range domain
	// counts are InvalidArgument.
	PutAvailabilitySet(ctx context.Context, set AzureAvailabilitySet) (*AzureAvailabilitySet, error)
	GetAvailabilitySet(ctx context.Context, subscription, resourceGroup, name string) (*AzureAvailabilitySet, error)
	// ListAvailabilitySets lists the sets of a subscription, narrowed to one
	// resource group when resourceGroup is set.
	ListAvailabilitySets(ctx context.Context, subscription, resourceGroup string) ([]AzureAvailabilitySet, error)
	DeleteAvailabilitySet(ctx context.Context, subscription, resourceGroup, name string) error
}

// AzureProximityPlacementGroup is a Microsoft.Compute/proximityPlacementGroups
// resource.
type AzureProximityPlacementGroup struct {
	Name          string
	Subscription  string
	ResourceGroup string
	Location      string
	Tags          map[string]string
	Zones         []string
	// Type is "Standard" or "Ultra".
	Type string
	// VMSizes is the intent.vmSizes list the group was created for.
	VMSizes []string
}

// AzureProximityPlacementGroups is an optional Azure-only capability for
// proximity placement groups. Only the Azure VM mock implements it.
type AzureProximityPlacementGroups interface {
	// PutProximityPlacementGroup creates or replaces the group. An unknown
	// group type is InvalidArgument.
	PutProximityPlacementGroup(
		ctx context.Context, ppg AzureProximityPlacementGroup,
	) (*AzureProximityPlacementGroup, error)
	GetProximityPlacementGroup(
		ctx context.Context, subscription, resourceGroup, name string,
	) (*AzureProximityPlacementGroup, error)
	// ListProximityPlacementGroups lists the groups of a subscription,
	// narrowed to one resource group when resourceGroup is set.
	ListProximityPlacementGroups(
		ctx context.Context, subscription, resourceGroup string,
	) ([]AzureProximityPlacementGroup, error)
	DeleteProximityPlacementGroup(ctx context.Context, subscription, resourceGroup, name string) error
}

// AzureDiskEncryptionKey is a Key Vault key reference of a disk encryption set.
type AzureDiskEncryptionKey struct {
	KeyURL        string
	SourceVaultID string
}

// AzureDiskEncryptionSet is a Microsoft.Compute/diskEncryptionSets resource.
type AzureDiskEncryptionSet struct {
	Name          string
	Subscription  string
	ResourceGroup string
	Location      string
	Tags          map[string]string
	// Identity is the resolved managed identity (system-assigned ids are
	// minted by the provider); nil when the set has none.
	Identity       *ManagedIdentity
	EncryptionType string
	ActiveKey      AzureDiskEncryptionKey
	// RotationToLatestKeyVersionEnabled makes the set follow the key's latest
	// version.
	RotationToLatestKeyVersionEnabled bool
	FederatedClientID                 string
}

// AzureDiskEncryptionSets is an optional Azure-only capability for disk
// encryption sets. Only the Azure VM mock implements it.
type AzureDiskEncryptionSets interface {
	// PutDiskEncryptionSet creates or replaces the set and resolves its
	// identity. An unknown encryption type is InvalidArgument.
	PutDiskEncryptionSet(ctx context.Context, des AzureDiskEncryptionSet) (*AzureDiskEncryptionSet, error)
	GetDiskEncryptionSet(
		ctx context.Context, subscription, resourceGroup, name string,
	) (*AzureDiskEncryptionSet, error)
	// ListDiskEncryptionSets lists the sets of a subscription, narrowed to one
	// resource group when resourceGroup is set.
	ListDiskEncryptionSets(
		ctx context.Context, subscription, resourceGroup string,
	) ([]AzureDiskEncryptionSet, error)
	DeleteDiskEncryptionSet(ctx context.Context, subscription, resourceGroup, name string) error
}

// AzureDedicatedHostGroup is a Microsoft.Compute/hostGroups resource.
type AzureDedicatedHostGroup struct {
	Name          string
	Subscription  string
	ResourceGroup string
	Location      string
	Tags          map[string]string
	Zones         []string
	// PlatformFaultDomainCount is the number of fault domains the group
	// spans (1 to 5). It cannot change after creation.
	PlatformFaultDomainCount  int
	SupportAutomaticPlacement bool
	UltraSSDEnabled           bool
}

// AzureDedicatedHost is a Microsoft.Compute/hostGroups/hosts resource.
type AzureDedicatedHost struct {
	Name          string
	Subscription  string
	ResourceGroup string
	HostGroup     string
	Location      string
	Tags          map[string]string
	// SKUName is the host type, e.g. "DSv3-Type1". It cannot change.
	SKUName string
	// PlatformFaultDomain is the host's fault domain in its group. It cannot
	// change.
	PlatformFaultDomain int
	// AutoReplaceOnFailure is nil on input when the caller left it unset; the
	// provider defaults it to true.
	AutoReplaceOnFailure *bool
	LicenseType          string
	// HostID, TimeCreated and ProvisioningTime are set by the provider.
	HostID           string
	TimeCreated      string
	ProvisioningTime string
}

// AzureDedicatedHosts is an optional Azure-only capability for dedicated host
// groups and their hosts. Only the Azure VM mock implements it.
//
//nolint:dupl // same parent/child CRUD shape as the other Azure compute capabilities, different resource.
type AzureDedicatedHosts interface {
	// PutDedicatedHostGroup creates or replaces a group. A fault domain count
	// out of range, or a change to it or to the zones, is InvalidArgument.
	PutDedicatedHostGroup(ctx context.Context, group AzureDedicatedHostGroup) (*AzureDedicatedHostGroup, error)
	GetDedicatedHostGroup(ctx context.Context, subscription, resourceGroup, name string) (*AzureDedicatedHostGroup, error)
	// ListDedicatedHostGroups lists the groups of a subscription, narrowed to
	// one resource group when resourceGroup is set.
	ListDedicatedHostGroups(ctx context.Context, subscription, resourceGroup string) ([]AzureDedicatedHostGroup, error)
	// DeleteDedicatedHostGroup is FailedPrecondition while the group still
	// has hosts.
	DeleteDedicatedHostGroup(ctx context.Context, subscription, resourceGroup, name string) error
	// PutDedicatedHost creates or replaces a host. The group must exist
	// (NotFound otherwise).
	PutDedicatedHost(ctx context.Context, host AzureDedicatedHost) (*AzureDedicatedHost, error)
	GetDedicatedHost(ctx context.Context, subscription, resourceGroup, group, name string) (*AzureDedicatedHost, error)
	ListDedicatedHosts(ctx context.Context, subscription, resourceGroup, group string) ([]AzureDedicatedHost, error)
	DeleteDedicatedHost(ctx context.Context, subscription, resourceGroup, group, name string) error
	// RedeployDedicatedHost moves a host to another node.
	RedeployDedicatedHost(ctx context.Context, subscription, resourceGroup, group, name string) error
}

// AzureCapacityReservationGroup is a Microsoft.Compute/capacityReservationGroups
// resource.
type AzureCapacityReservationGroup struct {
	Name          string
	Subscription  string
	ResourceGroup string
	Location      string
	Tags          map[string]string
	// Zones cannot change after creation.
	Zones []string
	// SharedSubscriptionIDs is sharingProfile.subscriptionIds.
	SharedSubscriptionIDs []string
}

// AzureCapacityReservation is a
// Microsoft.Compute/capacityReservationGroups/capacityReservations resource.
type AzureCapacityReservation struct {
	Name          string
	Subscription  string
	ResourceGroup string
	Group         string
	Location      string
	Tags          map[string]string
	// Zones holds at most one zone, which must be one of the group's.
	Zones []string
	// SKUName is the VM size reserved; it cannot change.
	SKUName  string
	Capacity int64
	// ReservationID, PlatformFaultDomainCount, TimeCreated and
	// ProvisioningTime are set by the provider.
	ReservationID            string
	PlatformFaultDomainCount int
	TimeCreated              string
	ProvisioningTime         string
}

// AzureCapacityReservations is an optional Azure-only capability for capacity
// reservation groups and their reservations. Only the Azure VM mock
// implements it.
//
//nolint:dupl // same parent/child CRUD shape as the other Azure compute capabilities, different resource.
type AzureCapacityReservations interface {
	// PutCapacityReservationGroup creates or replaces a group. A change to
	// the zones is InvalidArgument.
	PutCapacityReservationGroup(
		ctx context.Context, group AzureCapacityReservationGroup,
	) (*AzureCapacityReservationGroup, error)
	GetCapacityReservationGroup(
		ctx context.Context, subscription, resourceGroup, name string,
	) (*AzureCapacityReservationGroup, error)
	ListCapacityReservationGroups(
		ctx context.Context, subscription, resourceGroup string,
	) ([]AzureCapacityReservationGroup, error)
	// DeleteCapacityReservationGroup is FailedPrecondition while the group
	// still has reservations.
	DeleteCapacityReservationGroup(ctx context.Context, subscription, resourceGroup, name string) error
	// PutCapacityReservation creates or replaces a reservation. The group
	// must exist (NotFound otherwise).
	PutCapacityReservation(ctx context.Context, res AzureCapacityReservation) (*AzureCapacityReservation, error)
	GetCapacityReservation(
		ctx context.Context, subscription, resourceGroup, group, name string,
	) (*AzureCapacityReservation, error)
	ListCapacityReservations(
		ctx context.Context, subscription, resourceGroup, group string,
	) ([]AzureCapacityReservation, error)
	DeleteCapacityReservation(ctx context.Context, subscription, resourceGroup, group, name string) error
}

// AzureGallery is a Microsoft.Compute/galleries (Azure Compute Gallery)
// resource.
type AzureGallery struct {
	Name          string
	Subscription  string
	ResourceGroup string
	Location      string
	Tags          map[string]string
	Description   string
	// SharingPermission is sharingProfile.permissions: Private, Groups or
	// Community; empty when the gallery has no sharing profile.
	SharingPermission string
	// SoftDeleteEnabled is softDeletePolicy.isSoftDeleteEnabled; nil when
	// the gallery has no policy.
	SoftDeleteEnabled *bool
}

// AzureGalleryImage is a Microsoft.Compute/galleries/images (image
// definition) resource.
type AzureGalleryImage struct {
	Name          string
	Subscription  string
	ResourceGroup string
	Gallery       string
	Location      string
	Tags          map[string]string
	// OSType, OSState, the publisher/offer/sku identifier, HyperVGeneration
	// and Architecture cannot change after creation.
	OSType           string
	OSState          string
	Publisher        string
	Offer            string
	SKU              string
	HyperVGeneration string
	Architecture     string
	// Properties holds the other definition properties (description, eula,
	// features, recommended, ...) as the caller sent them.
	Properties map[string]any
}

// AzureGalleryTargetRegion is one publishingProfile.targetRegions entry.
type AzureGalleryTargetRegion struct {
	Name                 string
	RegionalReplicaCount int
	StorageAccountType   string
	ExcludeFromLatest    bool
}

// AzureGalleryImageVersion is a Microsoft.Compute/galleries/images/versions
// resource.
type AzureGalleryImageVersion struct {
	Name          string
	Subscription  string
	ResourceGroup string
	Gallery       string
	Image         string
	Location      string
	Tags          map[string]string
	// SourceID is storageProfile.source.id; OSDiskSourceID is
	// storageProfile.osDiskImage.source.id. One of them is required and
	// neither can change.
	SourceID          string
	OSDiskSourceID    string
	OSDiskSizeGB      int
	OSDiskHostCaching string
	TargetRegions     []AzureGalleryTargetRegion
	ReplicaCount      int
	// StorageAccountType and ReplicationMode default to Standard_LRS and
	// Full.
	StorageAccountType string
	ReplicationMode    string
	ExcludeFromLatest  bool
	EndOfLifeDate      string
	// PublishedDate is set by the provider.
	PublishedDate                      string
	AllowDeletionOfReplicatedLocations bool
}

// AzureGalleries is an optional Azure-only capability for Azure Compute
// Galleries, their image definitions and image versions. Only the Azure VM
// mock implements it.
type AzureGalleries interface {
	// PutGallery creates or replaces a gallery. An invalid name is
	// InvalidArgument.
	PutGallery(ctx context.Context, gallery AzureGallery) (*AzureGallery, error)
	GetGallery(ctx context.Context, subscription, resourceGroup, name string) (*AzureGallery, error)
	ListGalleries(ctx context.Context, subscription, resourceGroup string) ([]AzureGallery, error)
	// DeleteGallery is FailedPrecondition while the gallery has image
	// definitions.
	DeleteGallery(ctx context.Context, subscription, resourceGroup, name string) error
	// PutGalleryImage creates or replaces an image definition. The gallery
	// must exist (NotFound); a second definition with the same identifier is
	// AlreadyExists.
	PutGalleryImage(ctx context.Context, image AzureGalleryImage) (*AzureGalleryImage, error)
	GetGalleryImage(ctx context.Context, subscription, resourceGroup, gallery, name string) (*AzureGalleryImage, error)
	ListGalleryImages(ctx context.Context, subscription, resourceGroup, gallery string) ([]AzureGalleryImage, error)
	// DeleteGalleryImage is FailedPrecondition while the definition has
	// versions.
	DeleteGalleryImage(ctx context.Context, subscription, resourceGroup, gallery, name string) error
	// PutGalleryImageVersion creates or replaces a version. The image
	// definition must exist (NotFound).
	PutGalleryImageVersion(ctx context.Context, version AzureGalleryImageVersion) (*AzureGalleryImageVersion, error)
	GetGalleryImageVersion(
		ctx context.Context, subscription, resourceGroup, gallery, image, name string,
	) (*AzureGalleryImageVersion, error)
	ListGalleryImageVersions(
		ctx context.Context, subscription, resourceGroup, gallery, image string,
	) ([]AzureGalleryImageVersion, error)
	DeleteGalleryImageVersion(ctx context.Context, subscription, resourceGroup, gallery, image, name string) error
}

// KeyPairGenerator is an optional Azure-only capability for the ARM
// sshPublicKeys generateKeyPair action, which generates a fresh RSA key pair
// server-side, stores the public key on the resource, and returns both the
// public and (one-time) private key. Only the Azure mock implements it.
type KeyPairGenerator interface {
	GenerateKeyPair(ctx context.Context, name string) (*KeyPairInfo, error)
}

// ConsoleReader is an optional capability a Compute implementation may provide
// to return an instance's console output. It is served by the real
// config.ComputeEngine backing an instance; a provider with no engine wired
// returns empty output. The server type-asserts for it so implementations that
// do not support console output (Azure, GCP) are unaffected.
type ConsoleReader interface {
	GetConsoleOutput(ctx context.Context, instanceID string) ([]byte, error)
}

// ConsoleOutput is an instance's console output and when it was last updated,
// the two values AWS GetConsoleOutput returns.
type ConsoleOutput struct {
	Output    []byte
	Timestamp time.Time
}

// CopySnapshotInput describes an AWS EC2 CopySnapshot request. SourceRegion is
// required by the API but ignored by the single-region emulator.
type CopySnapshotInput struct {
	SourceRegion     string
	SourceSnapshotID string
	Description      string
	Encrypted        bool
	KmsKeyID         string
	Tags             map[string]string
}

// RegisterImageInput describes an AWS EC2 RegisterImage request.
type RegisterImageInput struct {
	Name                string
	Description         string
	Architecture        string
	RootDeviceName      string
	VirtualizationType  string
	BlockDeviceMappings []ImageBlockDeviceMapping
	Tags                map[string]string
}

// ImportKeyPairInput describes an AWS EC2 ImportKeyPair request. PublicKeyMaterial
// is the decoded public key (OpenSSH or PEM), not the base64 wire form.
type ImportKeyPairInput struct {
	Name              string
	PublicKeyMaterial []byte
	Tags              map[string]string
}

// ModifyVolumeInput describes an AWS EC2 ModifyVolume request. A zero numeric
// field or empty VolumeType means "leave unchanged".
type ModifyVolumeInput struct {
	VolumeID   string
	Size       int
	IOPS       int
	Throughput int
	VolumeType string
}

// VolumeModification describes the state of an in-progress AWS EC2 ModifyVolume,
// mirroring the API's VolumeModification structure.
type VolumeModification struct {
	VolumeID           string
	ModificationState  string // "modifying", "optimizing", "completed", "failed"
	StartTime          string
	Progress           int
	OriginalSize       int
	OriginalIOPS       int
	OriginalThroughput int
	OriginalVolumeType string
	TargetSize         int
	TargetIOPS         int
	TargetThroughput   int
	TargetVolumeType   string
}

// SnapshotCopier is an optional AWS-only capability for EC2 CopySnapshot. It is
// discovered by type assertion; clouds that do not model EBS snapshot copies
// (Azure, GCP, OCI) simply do not implement it.
type SnapshotCopier interface {
	CopySnapshot(ctx context.Context, input CopySnapshotInput) (*SnapshotInfo, error)
}

// ImageRegistrar is an optional AWS-only capability for EC2 RegisterImage
// (registering an AMI from block device mappings). Discovered by type assertion.
type ImageRegistrar interface {
	RegisterImage(ctx context.Context, input RegisterImageInput) (*ImageInfo, error)
}

// SnapshotAttributeModifier is an optional AWS-only capability for the EC2
// snapshot-sharing round-trip: ModifySnapshotAttribute persists the
// createVolumePermission attribute and DescribeSnapshotAttribute reads it back.
// Discovered by type assertion.
type SnapshotAttributeModifier interface {
	ModifySnapshotAttribute(ctx context.Context, input ModifySnapshotAttributeInput) error
	DescribeSnapshotVolumePermissions(ctx context.Context, snapshotID string) ([]SnapshotCreateVolumePermission, error)
}

// ImageCopier is an optional AWS-only capability for EC2 CopyImage (aws_ami_copy).
// Discovered by type assertion.
type ImageCopier interface {
	CopyImage(ctx context.Context, input CopyImageInput) (*ImageInfo, error)
}

// ImageTagUpdater is an optional capability for updating the user tags of an
// existing image in place, backing the Azure Microsoft.Compute/images PATCH
// (ImageUpdate) tag update. A nil tags map leaves existing user tags untouched;
// a non-nil map (including an empty map) replaces user tags wholesale. Reserved
// cloudemu:-prefixed bookkeeping tags are always preserved by the provider.
// Providers that model managed images implement it; the Azure images wire
// handler discovers it by type assertion.
type ImageTagUpdater interface {
	UpdateImageTags(ctx context.Context, id string, tags map[string]string) (*ImageInfo, error)
}

// PlacementGroupConfig describes an EC2 placement group to create.
type PlacementGroupConfig struct {
	Name           string
	Strategy       string // "cluster", "spread", or "partition"
	PartitionCount int
	SpreadLevel    string
	Tags           map[string]string
}

// PlacementGroup describes an EC2 placement group.
type PlacementGroup struct {
	ID             string
	Name           string
	Strategy       string
	State          string // "available", "pending", "deleting", "deleted"
	PartitionCount int
	SpreadLevel    string
	Tags           map[string]string
}

// PlacementGroups is an optional AWS-only capability for EC2 placement groups
// (aws_placement_group). Discovered by type assertion.
type PlacementGroups interface {
	CreatePlacementGroup(ctx context.Context, config PlacementGroupConfig) (*PlacementGroup, error)
	DeletePlacementGroup(ctx context.Context, name string) error
	DescribePlacementGroups(ctx context.Context, names, ids []string) ([]PlacementGroup, error)
}

// ImageAttributeModifier is an optional AWS-only capability for the EC2 AMI
// launchPermission round-trip: ModifyImageAttribute persists launchPermission
// grants (aws_ami_launch_permission) and DescribeImageAttribute reads them back.
// Discovered by type assertion.
type ImageAttributeModifier interface {
	ModifyImageAttribute(ctx context.Context, input ModifyImageAttributeInput) error
	DescribeImageLaunchPermissions(ctx context.Context, imageID string) ([]ImageLaunchPermission, error)
}

// KeyPairImporter is an optional AWS-only capability for EC2 ImportKeyPair
// (importing an externally-generated public key). Discovered by type assertion.
type KeyPairImporter interface {
	ImportKeyPair(ctx context.Context, input ImportKeyPairInput) (*KeyPairInfo, error)
}

// VolumeModifier is an optional AWS-only capability for EC2 ModifyVolume
// (elastic volume resize / IOPS / throughput / type change). Discovered by
// type assertion.
type VolumeModifier interface {
	ModifyVolume(ctx context.Context, input ModifyVolumeInput) (*VolumeModification, error)
}

// AzureRunCommands is an OPTIONAL capability, discovered by type assertion: the
// built-in run commands Azure lists for a location.
type AzureRunCommands interface {
	ListRunCommands(ctx context.Context, location string) ([]RunCommandDocument, error)
	// GetRunCommand returns one command with its script, or NotFound.
	GetRunCommand(ctx context.Context, location, id string) (*RunCommandDocument, error)
}

// RunCommandDocument describes a built-in run command of an Azure VM.
type RunCommandDocument struct {
	Schema      string
	ID          string
	OSType      string
	Label       string
	Description string
	Script      []string
}
