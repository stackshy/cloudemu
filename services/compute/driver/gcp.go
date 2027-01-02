package driver

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// The interfaces below are what Compute Engine adds to the portable driver. A
// provider implements them next to Compute. An empty project is the
// provider's default project, and a read of an absent resource is NotFound.

// GCPInstances changes instances in the ways only Compute Engine offers.
type GCPInstances interface {
	// UpdateInstanceGCP applies a change that is allowed in any state.
	UpdateInstanceGCP(ctx context.Context, instanceID string, u *GCPInstanceUpdate) error
	// UpdateStoppedInstanceGCP applies a change allowed only on a stopped
	// instance. what names the change in the error.
	UpdateStoppedInstanceGCP(ctx context.Context, instanceID, what string, u *GCPInstanceUpdate) error
	// MoveInstanceNICGCP moves a stopped instance's interface to another subnetwork.
	MoveInstanceNICGCP(ctx context.Context, instanceID string, u *GCPInstanceUpdate) error
	// SimulateMaintenanceEventGCP simulates a host maintenance event.
	SimulateMaintenanceEventGCP(ctx context.Context, instanceID string) error
	// MutateInstanceGCP merges set into the tags of an instance in any state,
	// drops the remove keys and sets a non-empty machine type.
	MutateInstanceGCP(ctx context.Context, instanceID string, set map[string]string, remove []string, machineType string) error
	// RemoveInstance deletes an instance and leaves no terminated record.
	RemoveInstance(ctx context.Context, instanceID string) error
	// SuspendInstancesGCP suspends running instances.
	SuspendInstancesGCP(ctx context.Context, instanceIDs []string) error
	// ResumeInstancesGCP resumes suspended instances.
	ResumeInstancesGCP(ctx context.Context, instanceIDs []string) error
}

// GCPDisks grows disks and attaches them with their auto-delete flag.
type GCPDisks interface {
	// ListDisksGCP returns the disks of a zone or, for the scope "regions", of
	// a region. A location Compute Engine does not have is a NotFound.
	ListDisksGCP(ctx context.Context, scope, location string) ([]VolumeInfo, error)
	// ResizeVolumeGCP grows a disk.
	ResizeVolumeGCP(ctx context.Context, volumeID string, sizeGb int) error
	// AttachDiskGCP attaches a disk to an instance as device. An empty device gets
	// the default name, see GCPDeviceName.
	AttachDiskGCP(ctx context.Context, instanceID, volumeID, device string, autoDelete bool) error
	// SetDiskAutoDeleteGCP sets whether an attached disk goes with its instance,
	// in the disk and in the disk list of the instance. For a disk that is only in
	// that list, volumeID is its device name.
	SetDiskAutoDeleteGCP(ctx context.Context, volumeID, instanceID string, autoDelete bool) error
}

// GCPImagePatch is the change of images.patch. A nil Description or Family stays
// as it is and an empty one is removed. Labels are merged and the Remove keys
// are dropped.
type GCPImagePatch struct {
	Description *string
	Family      *string
	Labels      map[string]string
	Remove      []string
}

// GCPResourceLabels changes the labels of disks, images and snapshots: set is
// checked and merged, and the remove keys are dropped.
type GCPResourceLabels interface {
	SetVolumeLabelsGCP(ctx context.Context, volumeID string, set map[string]string, remove []string) error
	SetImageLabelsGCP(ctx context.Context, imageID string, set map[string]string, remove []string) error
	SetSnapshotLabelsGCP(ctx context.Context, snapshotID string, set map[string]string, remove []string) error
	// PatchImageGCP changes an image's description, family and labels.
	PatchImageGCP(ctx context.Context, imageID string, p *GCPImagePatch) error
}

// GCPImages is what Compute Engine adds to images: families and deprecation.
type GCPImages interface {
	// ImageFromFamilyGCP returns the newest image of a family that is not deprecated.
	ImageFromFamilyGCP(ctx context.Context, family string) (*ImageInfo, error)
	// DeprecateImageGCP sets or clears an image's deprecation status.
	DeprecateImageGCP(ctx context.Context, imageID string, d *GCPImageDeprecation) error
}

// GCPInstanceTemplates manages instance templates, which never change once
// created. An empty region is the global scope.
type GCPInstanceTemplates interface {
	// CreateInstanceTemplateGCP stores a template.
	CreateInstanceTemplateGCP(ctx context.Context, t GCPInstanceTemplate) error
	// GetInstanceTemplateGCP returns a template by name.
	GetInstanceTemplateGCP(ctx context.Context, project, region, name string) (*GCPInstanceTemplate, error)
	// ListInstanceTemplatesGCP returns the templates of one scope, by name.
	ListInstanceTemplatesGCP(ctx context.Context, project, region string) ([]GCPInstanceTemplate, error)
	// AllInstanceTemplatesGCP returns the templates of every scope, global first.
	AllInstanceTemplatesGCP(ctx context.Context, project string) ([]GCPInstanceTemplate, error)
	// DeleteInstanceTemplateGCP deletes a template no instance group uses.
	DeleteInstanceTemplateGCP(ctx context.Context, project, region, name string) error
}

// GCPInstanceGroupManagers manages managed instance groups. scope is the zone
// of a zonal group or the region of a regional one.
type GCPInstanceGroupManagers interface {
	// CreateInstanceGroupManagerGCP stores a group whose templates exist.
	CreateInstanceGroupManagerGCP(ctx context.Context, igm GCPInstanceGroupManager) error
	// GetInstanceGroupManagerGCP returns a group by name.
	GetInstanceGroupManagerGCP(ctx context.Context, project, scope, name string) (*GCPInstanceGroupManager, error)
	// ListInstanceGroupManagersGCP returns the groups of one zone or region.
	ListInstanceGroupManagersGCP(ctx context.Context, project, scope string) ([]GCPInstanceGroupManager, error)
	// AllInstanceGroupManagersGCP returns the groups of every zone and region.
	AllInstanceGroupManagersGCP(ctx context.Context, project string) ([]GCPInstanceGroupManager, error)
	// DeleteInstanceGroupManagerGCP deletes a group. An absent one is no error.
	DeleteInstanceGroupManagerGCP(ctx context.Context, project, scope, name string) error
	// DeleteUnusedInstanceGroupManagerGCP deletes a group whose instance group
	// no backend service uses (instanceGroupManagers.delete).
	DeleteUnusedInstanceGroupManagerGCP(ctx context.Context, project, scope, name string) error
	// ResizeInstanceGroupManagerGCP sets the target size of a group.
	ResizeInstanceGroupManagerGCP(ctx context.Context, project, scope, name string, size int) error
	// UpdateInstanceGroupManagerGCP stores what edit makes of the group. edit
	// may run more than once and must not call the driver.
	UpdateInstanceGroupManagerGCP(ctx context.Context, project, scope, name string,
		edit func(GCPInstanceGroupManager) (GCPInstanceGroupManager, error)) error
}

// GCPProjects holds the Compute Engine settings of a project.
type GCPProjects interface {
	// GetProjectSettingsGCP returns the settings; a project never written has the defaults.
	GetProjectSettingsGCP(ctx context.Context, project string) (*GCPProjectSettings, error)
	// SetCommonInstanceMetadataGCP replaces the common instance metadata. A
	// fingerprint that is not empty must match the current one.
	SetCommonInstanceMetadataGCP(ctx context.Context, project, fingerprint string, items []GCPMetadataItem) error
	// SetDefaultNetworkTierGCP sets the default network tier.
	SetDefaultNetworkTierGCP(ctx context.Context, project, tier string) error
}

// GCPInstanceTemplate is the in-memory record of a GCE instance template, global or regional
// (compute#instanceTemplate). Templates are immutable in GCP, so the request
// body is kept as-is in Spec and echoed on read; only the fields the emulator
// computes (id, creation time) are modeled. Host-dependent links are built by
// the wire handler.
type GCPInstanceTemplate struct {
	Project   string          `json:"project,omitempty"`
	Name      string          `json:"name"`
	Region    string          `json:"region,omitempty"`
	Spec      json.RawMessage `json:"spec,omitempty"`
	CreatedAt string          `json:"createdAt,omitempty"`
}

// GCPTemplateRef is how a managed instance group refers to a template: the bare
// name for a global one, "regions/{region}/{name}" for a regional one.
func GCPTemplateRef(region, name string) string {
	if region == "" {
		return name
	}

	return "regions/" + region + "/" + name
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
	// NodePool marks the group a GKE node pool made. A pool changes and removes
	// only such a group.
	NodePool bool `json:"nodePool,omitempty"`
}

// Scope returns the zone of a zonal group or the region of a regional one.
func (igm *GCPInstanceGroupManager) Scope() string {
	if igm.Zone != "" {
		return igm.Zone
	}

	return igm.Region
}

// GCPNetworkTierPremium is the default network tier of a project.
const GCPNetworkTierPremium = "PREMIUM"

// GCPMetadataItem is one project-wide (common instance) metadata entry.
type GCPMetadataItem struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// GCPProjectSettings is the per-project Compute state that is not tied to a
// resource: the common instance metadata and the default network tier.
// Version bumps on every metadata write so the fingerprint changes even when a
// write restores earlier content.
type GCPProjectSettings struct {
	Items       []GCPMetadataItem `json:"items,omitempty"`
	Version     int64             `json:"version,omitempty"`
	NetworkTier string            `json:"networkTier,omitempty"`
}

// Fingerprint returns the optimistic-concurrency token of the common instance
// metadata.
func (p *GCPProjectSettings) Fingerprint() string {
	h := fnv.New64a()

	var ver [8]byte

	binary.BigEndian.PutUint64(ver[:], uint64(p.Version)) //nolint:gosec // version is never negative

	_, _ = h.Write(ver[:])

	for _, it := range p.Items {
		_, _ = h.Write([]byte(it.Key))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(it.Value))
		_, _ = h.Write([]byte{0})
	}

	var out [8]byte

	binary.BigEndian.PutUint64(out[:], h.Sum64())

	return base64.StdEncoding.EncodeToString(out[:])
}

// SameGCPFingerprint compares two fingerprints. The field is bytes on the wire and
// gcloud re-encodes it with the URL-safe base64 alphabet, which the API accepts.
func SameGCPFingerprint(a, b string) bool {
	std := strings.NewReplacer("-", "+", "_", "/", "=", "")

	return std.Replace(a) == std.Replace(b)
}

// GCPImageDeprecationTag is the internal tag holding an image's deprecation status.
const GCPImageDeprecationTag = "cloudemu:gcpImageDeprecated"

// GCPImageDeprecation is compute#deprecationStatus.
type GCPImageDeprecation struct {
	State       string `json:"state,omitempty"`
	Replacement string `json:"replacement,omitempty"`
	Deprecated  string `json:"deprecated,omitempty"`
	Obsolete    string `json:"obsolete,omitempty"`
	Deleted     string `json:"deleted,omitempty"`
}

// GCPImageDeprecationOf returns the deprecation status recorded in an image's tags.
func GCPImageDeprecationOf(tags map[string]string) *GCPImageDeprecation {
	raw := tags[GCPImageDeprecationTag]
	if raw == "" {
		return nil
	}

	var d GCPImageDeprecation
	if json.Unmarshal([]byte(raw), &d) != nil {
		return nil
	}

	return &d
}

// GCPInstanceUpdate is a change to the parts of an instance that live on the
// record. Set entries are merged into the tag map and Remove keys deleted; an
// empty MachineType and nil NetworkTags or ServiceAccount keep the current value.
type GCPInstanceUpdate struct {
	Set         map[string]string
	Remove      []string
	MachineType string
	// NetworkTags replaces the network tags.
	NetworkTags *[]string
	// ServiceAccount replaces the service account; one with no email detaches it.
	ServiceAccount *GCPServiceAccount
	// NetworkID, SubnetworkID and PrivateIP are where MoveInstanceNICGCP moves
	// the interface.
	NetworkID    string
	SubnetworkID string
	PrivateIP    string
	// Interface, when set, must be the interface of the instance as it is now.
	Interface *GCPInterfaceRef
}

// GCPServiceAccount is the service account of an instance and its OAuth scopes.
type GCPServiceAccount struct {
	Email  string   `json:"email"`
	Scopes []string `json:"scopes,omitempty"`
}

// GCPNameTag is the tag holding the instance name the Compute Engine API gave it.
const GCPNameTag = "cloudemu:gcpName"

// GCPImageFamilyTag is the tag holding the family of an image of the project.
const GCPImageFamilyTag = "cloudemu:gcpImageFamily"

const (
	// GCPDiskNameTag and GCPSnapshotNameTag keep the GCP name of a disk and of a
	// snapshot, which the driver knows by an id of its own.
	GCPDiskNameTag     = "cloudemu:gcpDiskName"
	GCPSnapshotNameTag = "cloudemu:gcpSnapshotName"
)

// GCPInstanceTemplateID is the numeric id of a template. Terraform keys its read
// on it (self_link_unique).
func GCPInstanceTemplateID(region, name string) string {
	return idgen.GCPNumericID("instanceTemplates/" + GCPTemplateRef(region, name))
}
