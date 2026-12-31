package virtualmachines

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const jsonNull = "null"

var (
	errProfileFieldTwice = errors.New("osProfile field is set twice with different values")
	errNameFieldTwice    = errors.New("name field is set twice with different values")
)

// ARM JSON request/response shapes for Microsoft.Compute/virtualMachines.
//
// We model the minimum surface needed for SDK clients to decode responses
// and for tests to assert wire shapes. This is not a full ARM contract: many
// optional fields (extensions, plan, etc.) are intentionally omitted.

// vmRequest is the inbound shape for a PUT virtualMachines/{name} request.
type vmRequest struct {
	Location string            `json:"location"`
	Tags     map[string]string `json:"tags,omitempty"`
	Zones    []string          `json:"zones,omitempty"`
	// Identity is the managed-identity block, a sibling of properties at the
	// resource root (armcompute.VirtualMachine.Identity). Omitted (nil) means
	// the request did not touch identity; real Azure then preserves whatever
	// identity is already attached rather than clearing it.
	Identity *identity `json:"identity,omitempty"`
	// Plan is the marketplace purchase plan block, a top-level sibling of
	// properties (armcompute.VirtualMachine.Plan). It is required for VMs from a
	// third-party (paid/BYOL) marketplace image and immutable after create. The
	// property overlay cannot reach top-level fields, so the handler models it
	// explicitly (as it does zones/identity) to round-trip it on GET.
	Plan       *plan          `json:"plan,omitempty"`
	Properties vmRequestProps `json:"properties"`
}

// UnmarshalJSON keeps a name from every properties object in the body.
// encoding/json keeps the last object when the key is repeated with another
// spelling, and PATCH would then miss a name the earlier object changed.
func (r *vmRequest) UnmarshalJSON(data []byte) error {
	type plain vmRequest

	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}

	profiles, repeated, err := profilesFromProperties(fields)
	if err != nil {
		return err
	}

	*r = vmRequest(decoded)

	if !repeated || len(profiles) == 0 {
		return nil
	}

	merged, err := mergeOSProfiles(profiles)
	if err != nil {
		return err
	}

	r.Properties.OSProfile = &merged

	return nil
}

// profilesFromProperties reads the osProfile from every properties object.
// repeated is true when the body names properties more than once.
func profilesFromProperties(fields map[string]json.RawMessage) (profiles []osProfile, repeated bool, err error) {
	seen := 0

	for key, raw := range fields {
		if !strings.EqualFold(key, "properties") || string(raw) == jsonNull {
			continue
		}

		seen++

		var props vmRequestProps
		if err := json.Unmarshal(raw, &props); err != nil {
			return nil, false, err
		}

		if props.OSProfile != nil {
			profiles = append(profiles, *props.OSProfile)
		}
	}

	return profiles, seen > 1, nil
}

// plan is the ARM VirtualMachine.plan block (armcompute.Plan): the marketplace
// image's purchase plan: its offer name, publisher, product, and optional
// promotion code.
type plan struct {
	Name          string `json:"name,omitempty"`
	Publisher     string `json:"publisher,omitempty"`
	Product       string `json:"product,omitempty"`
	PromotionCode string `json:"promotionCode,omitempty"`
}

// identity is the ARM managed-service-identity envelope
// (armcompute.VirtualMachineIdentity): system-assigned and/or user-assigned
// identity configuration.
type identity struct {
	// Type is one of "None", "SystemAssigned", "UserAssigned",
	// "SystemAssigned,UserAssigned".
	Type string `json:"type,omitempty"`
	// PrincipalID/TenantID are read-only: Azure populates them once a
	// system-assigned identity is attached. A request sends neither; we
	// still decode them (and ignore the values) so a client that round-trips
	// a GET response back into a PUT body doesn't fail to decode.
	PrincipalID string `json:"principalId,omitempty"`
	TenantID    string `json:"tenantId,omitempty"`
	// UserAssignedIdentities is keyed by the full ARM resource ID of a
	// Microsoft.ManagedIdentity/userAssignedIdentities resource to attach. A
	// request sends an empty object per key; principalId/clientId are
	// read-only, populated on the response.
	UserAssignedIdentities map[string]*userAssignedIdentity `json:"userAssignedIdentities,omitempty"`
}

// userAssignedIdentity is one entry of identity.userAssignedIdentities: the
// read-only principal/client id pair Azure reports for an attached
// user-assigned identity.
type userAssignedIdentity struct {
	PrincipalID string `json:"principalId,omitempty"`
	ClientID    string `json:"clientId,omitempty"`
}

type vmRequestProps struct {
	HardwareProfile *hardwareProfile `json:"hardwareProfile,omitempty"`
	StorageProfile  *storageProfile  `json:"storageProfile,omitempty"`
	NetworkProfile  *networkProfile  `json:"networkProfile,omitempty"`
	OSProfile       *osProfile       `json:"osProfile,omitempty"`
	// Priority ("Spot"/"Regular") and LicenseType (hybrid-benefit marker) are
	// cost inputs the SDK sends under properties; we carry them to the driver.
	Priority    string `json:"priority,omitempty"`
	LicenseType string `json:"licenseType,omitempty"`
	// AvailabilitySet must name an existing availability set; the reference
	// itself is echoed back by the property overlay.
	AvailabilitySet *subResource `json:"availabilitySet,omitempty"`
	// ProximityPlacementGroup must name an existing proximity placement group
	// in the VM's location.
	ProximityPlacementGroup *subResource `json:"proximityPlacementGroup,omitempty"`
	// VirtualMachineScaleSet makes the VM a Flex scale-set member.
	VirtualMachineScaleSet *subResource `json:"virtualMachineScaleSet,omitempty"`
}

// UnmarshalJSON keeps a name from every osProfile object in the body.
// encoding/json keeps the last object when the key is repeated with another
// spelling, and PATCH would then miss a name the earlier object changed.
func (p *vmRequestProps) UnmarshalJSON(data []byte) error {
	type plain vmRequestProps

	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}

	var profiles []osProfile

	for key, raw := range fields {
		if !strings.EqualFold(key, "osProfile") || string(raw) == jsonNull {
			continue
		}

		var profile osProfile
		if err := json.Unmarshal(raw, &profile); err != nil {
			return err
		}

		profiles = append(profiles, profile)
	}

	*p = vmRequestProps(decoded)

	if len(profiles) <= 1 {
		return nil
	}

	merged, err := mergeOSProfiles(profiles)
	if err != nil {
		return err
	}

	p.OSProfile = &merged

	return nil
}

// mergeOSProfiles keeps a name that any repeated osProfile object supplied.
// Two objects that give the same field different values are refused.
func mergeOSProfiles(profiles []osProfile) (osProfile, error) {
	var merged osProfile

	for _, profile := range profiles {
		if err := mergeProfileField(&merged.CustomData, profile.CustomData); err != nil {
			return osProfile{}, err
		}

		if err := mergeProfileName(&merged.ComputerName, &merged.computerNameSet, profile.ComputerName, profile.computerNameSet); err != nil {
			return osProfile{}, err
		}

		if err := mergeProfileName(&merged.AdminUsername, &merged.adminUsernameSet, profile.AdminUsername, profile.adminUsernameSet); err != nil {
			return osProfile{}, err
		}
	}

	return merged, nil
}

func mergeProfileField(dst *string, src string) error {
	if src == "" {
		return nil
	}

	if *dst != "" && *dst != src {
		return errProfileFieldTwice
	}

	*dst = src

	return nil
}

func mergeProfileName(dst *string, set *bool, src string, srcSet bool) error {
	if !srcSet {
		return nil
	}

	if *set && *dst != src {
		return errProfileFieldTwice
	}

	*dst = src
	*set = true

	return nil
}

// subResource is an ARM {"id": ...} reference.
type subResource struct {
	ID string `json:"id,omitempty"`
}

type hardwareProfile struct {
	VMSize string `json:"vmSize,omitempty"`
}

type storageProfile struct {
	ImageReference *imageReference `json:"imageReference,omitempty"`
	OSDisk         *osDisk         `json:"osDisk,omitempty"`
	DataDisks      []dataDisk      `json:"dataDisks,omitempty"`
}

// osDisk carries the ARM storageProfile.osDisk shape. Beyond osType (a cost
// input), we model the fields needed to materialize the VM's OS managed disk as
// a real Microsoft.Compute/disks resource on create: its name, createOption
// (FromImage/Empty/Attach), size, managedDisk.storageAccountType, and the
// deleteOption that drives the VM-delete cascade.
type osDisk struct {
	OSType       string                 `json:"osType,omitempty"`
	Name         string                 `json:"name,omitempty"`
	CreateOption string                 `json:"createOption,omitempty"`
	DiskSizeGB   int                    `json:"diskSizeGB,omitempty"`
	Caching      string                 `json:"caching,omitempty"`
	ManagedDisk  *managedDiskParameters `json:"managedDisk,omitempty"`
	DeleteOption string                 `json:"deleteOption,omitempty"`
}

// dataDisk mirrors armcompute.DataDisk: one entry of storageProfile.dataDisks,
// either declaring a managed disk to attach (createOption "Attach" +
// managedDisk.id) or, on the PATCH Update path, marking an already-attached
// disk for detachment (toBeDetached).
type dataDisk struct {
	Lun          int                    `json:"lun"`
	Name         string                 `json:"name,omitempty"`
	CreateOption string                 `json:"createOption,omitempty"`
	DiskSizeGB   int                    `json:"diskSizeGB,omitempty"`
	Caching      string                 `json:"caching,omitempty"`
	ManagedDisk  *managedDiskParameters `json:"managedDisk,omitempty"`
	ToBeDetached bool                   `json:"toBeDetached,omitempty"`
	DetachOption string                 `json:"detachOption,omitempty"`
	// DeleteOption ("Delete"/"Detach") drives the VM-delete cascade for this
	// attachment: "Delete" deletes the managed disk with the VM, "Detach" (the
	// ARM default) leaves it. It is recorded on the attached volume via
	// AzureDiskDeleteOptioner.
	DeleteOption string `json:"deleteOption,omitempty"`
}

// managedDiskParameters references an existing Microsoft.Compute/disks
// resource a dataDisk entry attaches.
type managedDiskParameters struct {
	ID                 string `json:"id,omitempty"`
	StorageAccountType string `json:"storageAccountType,omitempty"`
}

type imageReference struct {
	ID        string `json:"id,omitempty"`
	Publisher string `json:"publisher,omitempty"`
	Offer     string `json:"offer,omitempty"`
	SKU       string `json:"sku,omitempty"`
	Version   string `json:"version,omitempty"`
}

type osProfile struct {
	ComputerName  string `json:"computerName,omitempty"`
	AdminUsername string `json:"adminUsername,omitempty"`
	// CustomData is the base64-encoded cloud-init/boot script Azure runs on
	// first boot: the customData field of the ARM osProfile. It maps to the
	// driver's InstanceConfig.UserData (base64-decoded) so a real compute engine
	// runs it as the boot script.
	CustomData string `json:"customData,omitempty"`
	// computerNameSet and adminUsernameSet record that the JSON body named the
	// field. An omitted field and an explicit empty string both decode as "".
	computerNameSet  bool
	adminUsernameSet bool
}

// UnmarshalJSON keeps an omitted osProfile name distinct from an explicit
// empty string, so PATCH can refuse the empty string and leave an omitted
// field unchanged.
func (o *osProfile) UnmarshalJSON(data []byte) error {
	type plain osProfile

	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}

	*o = osProfile(decoded)
	// encoding/json matches these keys without regard to case, so presence
	// has to accept the same spellings the decoder accepts. The decoder keeps
	// one value when two spellings disagree, so both values are read here.
	name, nameSet, err := foldedString(fields, "computerName")
	if err != nil {
		return err
	}

	user, userSet, err := foldedString(fields, "adminUsername")
	if err != nil {
		return err
	}

	if nameSet {
		o.ComputerName = name
		o.computerNameSet = true
	}

	if userSet {
		o.AdminUsername = user
		o.adminUsernameSet = true
	}

	return nil
}

// foldedString reads one JSON field under every spelling encoding/json accepts.
// Two spellings with different values are refused.
func foldedString(fields map[string]json.RawMessage, name string) (value string, set bool, err error) {
	for key, raw := range fields {
		if !strings.EqualFold(key, name) {
			continue
		}

		var next string
		if string(raw) != jsonNull {
			if err := json.Unmarshal(raw, &next); err != nil {
				return "", false, err
			}
		}

		if set && next != value {
			return "", false, fmt.Errorf("%s: %w", name, errNameFieldTwice)
		}

		value = next
		set = true
	}

	return value, set, nil
}

// bootDiagnosticsDataResult is the ARM response for
// POST virtualMachines/{name}/retrieveBootDiagnosticsData. It mirrors
// armcompute.RetrieveBootDiagnosticsDataResult: URIs the client downloads the
// captured console screenshot and serial log from. We point the serial-log URI
// back at this server so the captured boot output is retrievable.
type bootDiagnosticsDataResult struct {
	ConsoleScreenshotBlobURI string `json:"consoleScreenshotBlobUri,omitempty"`
	SerialConsoleLogBlobURI  string `json:"serialConsoleLogBlobUri,omitempty"`
}

// vmResponse is the outbound shape for a single VM. Mirrors the real ARM
// response closely enough that azure-sdk-for-go's armcompute.VirtualMachine
// JSON decoder is happy.
type vmResponse struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Type     string            `json:"type"`
	Location string            `json:"location"`
	Tags     map[string]string `json:"tags,omitempty"`
	Zones    []string          `json:"zones,omitempty"`
	// Identity echoes the managed-identity block attached to the VM, nil when
	// none is attached.
	Identity *identity `json:"identity,omitempty"`
	// Plan echoes the marketplace purchase plan the VM was created from, nil
	// for a VM from a first-party image.
	Plan       *plan           `json:"plan,omitempty"`
	Properties vmResponseProps `json:"properties"`
}

type vmResponseProps struct {
	VMID              string           `json:"vmId"`
	ProvisioningState string           `json:"provisioningState"`
	HardwareProfile   *hardwareProfile `json:"hardwareProfile,omitempty"`
	StorageProfile    *storageProfile  `json:"storageProfile,omitempty"`
	NetworkProfile    *networkProfile  `json:"networkProfile,omitempty"`
	OSProfile         *osProfile       `json:"osProfile,omitempty"`
	Priority          string           `json:"priority,omitempty"`
	LicenseType       string           `json:"licenseType,omitempty"`
	InstanceView      *instanceView    `json:"instanceView,omitempty"`
}

type instanceView struct {
	Statuses []instanceViewStatus `json:"statuses"`
}

type instanceViewStatus struct {
	Code          string `json:"code"`
	Level         string `json:"level"`
	DisplayStatus string `json:"displayStatus"`
	Message       string `json:"message,omitempty"`
}

// instanceViewResponse is the ARM VirtualMachineInstanceView returned by
// GET virtualMachines/{name}/instanceView.
type instanceViewResponse struct {
	ComputerName     string               `json:"computerName,omitempty"`
	OSName           string               `json:"osName,omitempty"`
	HyperVGeneration string               `json:"hyperVGeneration,omitempty"`
	VMAgent          *vmAgentInstanceView `json:"vmAgent,omitempty"`
	Disks            []diskInstanceView   `json:"disks,omitempty"`
	Statuses         []instanceViewStatus `json:"statuses"`
}

type vmAgentInstanceView struct {
	VMAgentVersion string               `json:"vmAgentVersion,omitempty"`
	Statuses       []instanceViewStatus `json:"statuses,omitempty"`
}

type diskInstanceView struct {
	Name     string               `json:"name,omitempty"`
	Statuses []instanceViewStatus `json:"statuses,omitempty"`
}

// vmListResponse is the outbound shape for a list operation.
type vmListResponse struct {
	Value []vmResponse `json:"value"`
}

// captureRequest is the body for POST virtualMachines/{name}/capture
// (armcompute.VirtualMachineCaptureParameters).
type captureRequest struct {
	VhdPrefix                string `json:"vhdPrefix"`
	DestinationContainerName string `json:"destinationContainerName"`
	OverwriteVhds            bool   `json:"overwriteVhds"`
}

// captureResponse is the VirtualMachineCaptureResult: an ARM deployment-template
// envelope whose resources recreate similar VMs from the captured disks.
type captureResponse struct {
	Schema         string            `json:"$schema"`
	ContentVersion string            `json:"contentVersion"`
	Parameters     map[string]any    `json:"parameters"`
	Resources      []captureResource `json:"resources"`
	ID             string            `json:"id"`
}

type captureResource struct {
	Type       string               `json:"type"`
	APIVersion string               `json:"apiVersion"`
	Properties captureResourceProps `json:"properties"`
}

type captureResourceProps struct {
	StorageProfile captureStorageProfile `json:"storageProfile"`
}

type captureStorageProfile struct {
	OSDisk captureOSDisk `json:"osDisk"`
}

type captureOSDisk struct {
	OSType string      `json:"osType"`
	Name   string      `json:"name"`
	Image  *captureVHD `json:"image,omitempty"`
}

type captureVHD struct {
	URI string `json:"uri"`
}
