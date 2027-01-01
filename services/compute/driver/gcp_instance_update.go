package driver

import (
	"cmp"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"strconv"
	"strings"
)

// GCPInterfaceName is the one network interface an instance has here.
const GCPInterfaceName = "nic0"

// GCPInternalTagPrefix starts the tags that hold emulator state. Every other tag
// is a label of the user.
const GCPInternalTagPrefix = "cloudemu:gcp"

const (
	// GCPMetadataTag holds the metadata items of an instance.
	GCPMetadataTag = "cloudemu:gcp:metadata"
	// GCPExtrasTag holds its GCPInstanceExtras.
	GCPExtrasTag = "cloudemu:gcp:extras"
)

// GCPInstanceExtras are the instance fields that round-trip as one block.
type GCPInstanceExtras struct {
	Description    string            `json:"description,omitempty"`
	Hostname       string            `json:"hostname,omitempty"`
	MinCPUPlatform string            `json:"minCpuPlatform,omitempty"`
	CanIPForward   bool              `json:"canIpForward"`
	DisplayDevice  *GCPDisplayDevice `json:"displayDevice,omitempty"`
}

// GCPDisplayDevice is compute#displayDevice.
type GCPDisplayDevice struct {
	EnableDisplay bool `json:"enableDisplay"`
}

// GCPInstanceExtrasOf returns the extras in the tags of an instance.
func GCPInstanceExtrasOf(tags map[string]string) GCPInstanceExtras {
	e, _ := decodeGCPTag[GCPInstanceExtras](tags, GCPExtrasTag)
	return e
}

// GCPInstanceReplacement is an instances.update: the whole instance as it is to
// be. The name, the hostname, the disks and the network interfaces have methods
// of their own, so they are only compared.
type GCPInstanceReplacement struct {
	GCPInstanceExtras
	Name string
	// Fingerprint is the one the caller read the instance at.
	Fingerprint string
	// MostDisruptiveAction is RESTART when a running instance may be restarted.
	MostDisruptiveAction string

	MachineType       string
	Disks             []GCPAttachedDisk
	NetworkInterfaces []GCPNetworkInterface
	Labels            map[string]string
	NetworkTags       []string
	Metadata          []GCPMetadataItem
	// ServiceAccounts is nil to keep the current one.
	ServiceAccounts    []GCPServiceAccount
	DeletionProtection bool
	// A nil Scheduling or Shielded is the default block.
	Scheduling *GCPScheduling
	Shielded   *GCPShieldedConfig
}

// GCPNetworkInterface is the network interface of an instance.
type GCPNetworkInterface struct {
	Network       string
	Subnetwork    string
	NetworkIP     string
	StackType     string
	AliasIPRanges json.RawMessage
	AccessConfigs []GCPAccessConfig
}

// GCPInterfaceRef names the interface a change is for, with the fingerprint the
// caller read it at.
type GCPInterfaceRef struct {
	Name        string
	Fingerprint string
}

// GCPInterfaceOf returns the interface of an instance, nil when it has none.
func GCPInterfaceOf(inst *Instance) *GCPNetworkInterface {
	configs := GCPAccessConfigsOf(inst.Tags)

	if inst.NetworkID == "" && inst.SubnetworkID == "" && inst.PrivateIP == "" && len(configs) == 0 {
		return nil
	}

	for i := range configs {
		configs[i].Kind = "compute#accessConfig"
	}

	settings := GCPNICSettingsOf(inst.Tags)

	return &GCPNetworkInterface{
		Network: inst.NetworkID, Subnetwork: inst.SubnetworkID, NetworkIP: inst.PrivateIP,
		StackType: settings.StackType, AliasIPRanges: settings.AliasIPRanges, AccessConfigs: configs,
	}
}

// Fingerprint changes with the interface.
func (n *GCPNetworkInterface) Fingerprint() string {
	return GCPFingerprint(gcpBaseName(n.Network), gcpBaseName(n.Subnetwork), n.NetworkIP, n.StackType,
		string(n.AliasIPRanges), encodeGCPTag(n.AccessConfigs))
}

// GCPInstanceFingerprint changes with everything a request can change on an
// instance.
func GCPInstanceFingerprint(inst *Instance) string {
	return GCPFingerprint(
		inst.ID, inst.InstanceType, inst.State, inst.NetworkID, inst.SubnetworkID, inst.PrivateIP,
		encodeGCPTag(inst.NetworkTags), encodeGCPTag(GCPServiceAccountsOf(inst)), encodeGCPTag(inst.Tags),
	)
}

// GCPServiceAccountsOf returns the service accounts of an instance with their scopes.
func GCPServiceAccountsOf(inst *Instance) []GCPServiceAccount {
	out := make([]GCPServiceAccount, 0, len(inst.ServiceAccounts))
	for _, email := range inst.ServiceAccounts {
		out = append(out, GCPServiceAccount{Email: email, Scopes: inst.ServiceAccountScopes})
	}

	return out
}

// GCPInstanceDisksOf returns the disks in the tags of an instance, each with its
// device name.
func GCPInstanceDisksOf(tags map[string]string) []GCPAttachedDisk {
	disks := GCPDisksOf(tags)
	for i := range disks {
		disks[i].DeviceName = cmp.Or(disks[i].DeviceName, GCPDeviceName(disks[i].Boot, tags[GCPNameTag], i))
	}

	return disks
}

// GCPDeviceName is the device name of the disk at index that was given none.
func GCPDeviceName(boot bool, instance string, index int) string {
	if boot {
		return instance
	}

	return "persistent-disk-" + strconv.Itoa(index)
}

// GCPFingerprint returns a fingerprint, 8 base64 bytes, that changes with parts.
func GCPFingerprint(parts ...string) string {
	h := fnv.New64a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}

	var buf [8]byte

	binary.BigEndian.PutUint64(buf[:], h.Sum64())

	return base64.StdEncoding.EncodeToString(buf[:])
}

func encodeGCPTag(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}

	return string(b)
}

func gcpBaseName(ref string) string { return ref[strings.LastIndex(ref, "/")+1:] }
