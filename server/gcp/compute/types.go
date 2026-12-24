package compute

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// flexInt decodes an integer that GCP clients may send as either a quoted
// string ("20") or a bare JSON number (20). Real GCP's compute API accepts both
// for size fields (sizeGb, diskSizeGb): the typed google.golang.org/api client
// marshals int64 ",string" fields as quoted strings, while the Terraform google
// provider builds its request bodies from a map[string]interface{} and marshals
// the raw number unquoted. A plain `int` with a `,string` struct tag rejects the
// unquoted form ("invalid use of ,string struct tag"), so the emulator must
// accept either encoding.
type flexInt int

// UnmarshalJSON accepts a JSON number, a quoted numeric string, or null/empty.
func (f *flexInt) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = 0
		return nil
	}

	s := string(bytes.Trim(b, `"`))
	if s == "" {
		*f = 0
		return nil
	}

	n, err := strconv.Atoi(s)
	if err != nil {
		return err
	}

	*f = flexInt(n)

	return nil
}

// GCP REST JSON shapes for compute#instance.
//
// Modeled on the public schema (https://cloud.google.com/compute/docs/reference/rest/v1/instances).
// Fields are the subset CloudEmu round-trips; extending is purely additive.

// instanceRequest is the inbound shape for POST .../instances (Insert).
type instanceRequest struct {
	Name               string             `json:"name"`
	MachineType        string             `json:"machineType"`
	Disks              []attachedDisk     `json:"disks,omitempty"`
	NetworkInterfaces  []networkInterface `json:"networkInterfaces,omitempty"`
	Tags               tagsBlock          `json:"tags,omitempty"`
	Labels             map[string]string  `json:"labels,omitempty"`
	Metadata           metadataBlock      `json:"metadata,omitempty"`
	ServiceAccounts    []serviceAccount   `json:"serviceAccounts,omitempty"`
	DeletionProtection bool               `json:"deletionProtection,omitempty"`
	instanceExtras
	// Scheduling and ShieldedInstanceConfig are pointers: nil means unset.
	Scheduling             *scheduling             `json:"scheduling,omitempty"`
	ShieldedInstanceConfig *shieldedInstanceConfig `json:"shieldedInstanceConfig,omitempty"`
}

// metadataBlock is GCP's instance metadata. The boot script is carried as a
// metadata item with key "startup-script"
// (https://cloud.google.com/compute/docs/instances/startup-scripts/linux).
type metadataBlock struct {
	Kind        string         `json:"kind,omitempty"`
	Items       []metadataItem `json:"items,omitempty"`
	Fingerprint string         `json:"fingerprint,omitempty"`
}

type metadataItem struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// attachedDisk models compute#attachedDisk on both the request (client sets
// boot/autoDelete/deviceName/initializeParams) and the response (we echo the
// resolved source self-link, diskSizeGb, type, mode).
type attachedDisk struct {
	Kind             string                `json:"kind,omitempty"`
	Boot             bool                  `json:"boot,omitempty"`
	AutoDelete       bool                  `json:"autoDelete"`
	DeviceName       string                `json:"deviceName,omitempty"`
	Index            int                   `json:"index,omitempty"`
	Source           string                `json:"source,omitempty"`
	DiskSizeGb       string                `json:"diskSizeGb,omitempty"`
	Type             string                `json:"type,omitempty"`
	Mode             string                `json:"mode,omitempty"`
	Interface        string                `json:"interface,omitempty"`
	InitializeParams *diskInitializeParams `json:"initializeParams,omitempty"`
}

type diskInitializeParams struct {
	DiskName    string `json:"diskName,omitempty"`
	SourceImage string `json:"sourceImage,omitempty"`
	DiskType    string `json:"diskType,omitempty"`
	DiskSizeGb  string `json:"diskSizeGb,omitempty"`
}

type networkInterface struct {
	Name        string `json:"name,omitempty"`
	Network     string `json:"network,omitempty"`
	Subnetwork  string `json:"subnetwork,omitempty"`
	NetworkIP   string `json:"networkIP,omitempty"`
	StackType   string `json:"stackType,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// AliasIPRanges round-trips verbatim.
	AliasIPRanges json.RawMessage `json:"aliasIpRanges,omitempty"`
	AccessConfigs []accessConfig  `json:"accessConfigs,omitempty"`
}

// accessConfig models compute#accessConfig, the external-IP mapping on a
// network interface. A ONE_TO_ONE_NAT config carries the instance's public IP:
// when natIP names a reserved compute#address that address flips RESERVED->IN_USE
// while the instance holds it; when natIP is omitted GCP assigns an ephemeral
// external IP, which CloudEmu synthesizes at insert time so a GET reflects one.
type accessConfig struct {
	Kind        string `json:"kind,omitempty"`
	Type        string `json:"type,omitempty"`
	Name        string `json:"name,omitempty"`
	NatIP       string `json:"natIP,omitempty"`
	NetworkTier string `json:"networkTier,omitempty"`

	SetPublicPtr        bool   `json:"setPublicPtr,omitempty"`
	PublicPtrDomainName string `json:"publicPtrDomainName,omitempty"`
}

type tagsBlock struct {
	Items       []string `json:"items,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"`
}

// scheduling models compute#scheduling. AutomaticRestart is a pointer so an
// unset value (server default) is distinguishable from an explicit false. The
// compound fields round-trip verbatim as raw JSON.
type scheduling struct {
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

// serviceAccount models compute#serviceAccount.
type serviceAccount struct {
	Email  string   `json:"email"`
	Scopes []string `json:"scopes,omitempty"`
}

// shieldedInstanceConfig models compute#shieldedInstanceConfig. The fields are
// pointers so a request that omits one gets the server default for it.
type shieldedInstanceConfig struct {
	EnableSecureBoot          *bool `json:"enableSecureBoot,omitempty"`
	EnableVtpm                *bool `json:"enableVtpm,omitempty"`
	EnableIntegrityMonitoring *bool `json:"enableIntegrityMonitoring,omitempty"`
}

// instanceResponse is the outbound shape for GET single, GET list element.
type instanceResponse struct {
	instanceExtras
	Kind                   string                  `json:"kind"`
	ID                     string                  `json:"id"`
	Name                   string                  `json:"name"`
	MachineType            string                  `json:"machineType"`
	Status                 string                  `json:"status"`
	Zone                   string                  `json:"zone"`
	SelfLink               string                  `json:"selfLink"`
	CreationTimestamp      string                  `json:"creationTimestamp,omitempty"`
	CPUPlatform            string                  `json:"cpuPlatform,omitempty"`
	LastStartTimestamp     string                  `json:"lastStartTimestamp,omitempty"`
	DeletionProtection     bool                    `json:"deletionProtection"`
	Disks                  []attachedDisk          `json:"disks,omitempty"`
	NetworkInterfaces      []networkInterface      `json:"networkInterfaces,omitempty"`
	Labels                 map[string]string       `json:"labels,omitempty"`
	LabelFingerprint       string                  `json:"labelFingerprint,omitempty"`
	Fingerprint            string                  `json:"fingerprint,omitempty"`
	Tags                   *tagsBlock              `json:"tags,omitempty"`
	Metadata               *metadataBlock          `json:"metadata,omitempty"`
	Scheduling             *scheduling             `json:"scheduling,omitempty"`
	ServiceAccounts        []serviceAccount        `json:"serviceAccounts,omitempty"`
	ShieldedInstanceConfig *shieldedInstanceConfig `json:"shieldedInstanceConfig,omitempty"`
}

// instanceListResponse is the outbound shape for GET .../instances.
type instanceListResponse struct {
	Kind          string             `json:"kind"`
	ID            string             `json:"id"`
	Items         []instanceResponse `json:"items"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
	SelfLink      string             `json:"selfLink"`
}

// instancesScopedList is one scope's bucket in an aggregated list.
type instancesScopedList struct {
	Instances []instanceResponse `json:"instances,omitempty"`
	Warning   *scopedListWarning `json:"warning,omitempty"`
}

type scopedListWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// aggregatedListResponse is the outbound shape for GET .../aggregated/instances.
type aggregatedListResponse struct {
	Kind          string                         `json:"kind"`
	ID            string                         `json:"id"`
	Items         map[string]instancesScopedList `json:"items"`
	NextPageToken string                         `json:"nextPageToken,omitempty"`
	SelfLink      string                         `json:"selfLink"`
}

// setLabelsRequest is the body of instances.setLabels.
type setLabelsRequest struct {
	Labels           map[string]string `json:"labels"`
	LabelFingerprint string            `json:"labelFingerprint,omitempty"`
}

// setMachineTypeRequest is the body of instances.setMachineType.
type setMachineTypeRequest struct {
	MachineType string `json:"machineType"`
}

// serialPortOutput is the outbound shape for
// GET .../instances/{name}/serialPort, the response of
// instances.getSerialPortOutput
// (https://cloud.google.com/compute/docs/reference/rest/v1/instances/getSerialPortOutput).
type serialPortOutput struct {
	Kind     string `json:"kind"`
	Contents string `json:"contents"`
	Start    string `json:"start"`
	Next     string `json:"next"`
	SelfLink string `json:"selfLink"`
}
