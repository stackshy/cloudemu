package vnet

import (
	"context"
	"fmt"
	"hash/fnv"
	"net"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Compile-time check that Mock serves the Azure network-interface surface.
var _ driver.AzureNetworkInterfaces = (*Mock)(nil)

// Allocation methods for an ipConfiguration's private IP.
const (
	allocationDynamic = "Dynamic"
	allocationStatic  = "Static"
)

// nicData is the stored Azure network interface, keyed by (resourceGroup, name).
type nicData struct {
	Name                   string
	ResourceGroup          string
	Location               string
	Tags                   map[string]string
	IPConfigs              []driver.AzureIPConfig
	IPForwarding           bool
	NetworkSecurityGroupID string
	MACAddress             string
	ResourceGUID           string
	ProvisioningState      string
	ETag                   string
	VirtualMachineID       string
}

// nicKey composes the store key from the ARM addressing pair. Resource-group
// names are case-insensitive in Azure, so it is lower-cased; the interface name
// is preserved as-is.
func nicKey(resourceGroup, name string) string {
	return strings.ToLower(resourceGroup) + "/" + name
}

// CreateOrUpdateNetworkInterface creates a NIC or updates it in place. It is
// idempotent by (resourceGroup, name): a second PUT to the same pair updates
// the existing interface rather than creating a duplicate, matching ARM.
func (m *Mock) CreateOrUpdateNetworkInterface(
	ctx context.Context, resourceGroup, name string, cfg driver.AzureNICConfig,
) (*driver.AzureNIC, error) {
	if resourceGroup == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "resource group is required")
	}

	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "network interface name is required")
	}

	if err := m.checkLoadBalancerRefs(ctx, cfg.IPConfigs); err != nil {
		return nil, err
	}

	m.nicMu.Lock()
	defer m.nicMu.Unlock()

	key := nicKey(resourceGroup, name)
	existing, isUpdate := m.nics.Get(key)

	requested := cfg.IPConfigs
	if isUpdate {
		requested = keepDynamicIPs(requested, existing.IPConfigs)
	}

	ipConfigs, err := m.resolveIPConfigs(requested, key)
	if err != nil {
		return nil, err
	}

	nic := &nicData{
		Name:                   name,
		ResourceGroup:          resourceGroup,
		Location:               cfg.Location,
		Tags:                   copyTags(cfg.Tags),
		IPConfigs:              ipConfigs,
		IPForwarding:           cfg.IPForwarding,
		NetworkSecurityGroupID: cfg.NetworkSecurityGroupID,
		ProvisioningState:      "Succeeded",
		ETag:                   `W/"` + idgen.GenerateID("etag-") + `"`,
	}

	if isUpdate {
		// Preserve server-assigned identity across updates, matching ARM.
		nic.MACAddress = existing.MACAddress
		nic.ResourceGUID = existing.ResourceGUID
		nic.VirtualMachineID = existing.VirtualMachineID
	} else {
		nic.MACAddress = generateMAC()
		nic.ResourceGUID = generateGUID()
	}

	m.nics.Set(key, nic)

	out := toAzureNIC(nic)

	return &out, nil
}

// GetNetworkInterface returns the NIC identified by (resourceGroup, name).
func (m *Mock) GetNetworkInterface(_ context.Context, resourceGroup, name string) (*driver.AzureNIC, error) {
	m.nicMu.RLock()
	defer m.nicMu.RUnlock()

	nic, ok := m.nics.Get(nicKey(resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "network interface %q not found in resource group %q", name, resourceGroup)
	}

	out := toAzureNIC(nic)

	return &out, nil
}

// DeleteNetworkInterface removes a NIC. A NIC attached to a VM cannot be
// deleted, matching ARM's 400 NicInUse.
func (m *Mock) DeleteNetworkInterface(_ context.Context, resourceGroup, name string) error {
	m.nicMu.Lock()
	defer m.nicMu.Unlock()

	key := nicKey(resourceGroup, name)

	nic, ok := m.nics.Get(key)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "network interface %q not found in resource group %q", name, resourceGroup)
	}

	if nic.VirtualMachineID != "" {
		return &driver.AzureNICInUseError{ResourceGroup: resourceGroup, Name: name, VMID: nic.VirtualMachineID}
	}

	m.nics.Delete(key)

	return nil
}

// AttachNetworkInterface associates the NIC identified by (resourceGroup,
// name) with vmID, the ARM resource id of the owning VM, the driver-layer
// hook the VM lifecycle uses to keep properties.virtualMachine in sync with
// networkProfile.networkInterfaces. Matching real Azure, a NIC attaches to
// only one VM at a time: attaching it to a second, different VM is rejected.
// Re-attaching the same vmID is idempotent, matching ARM's idempotent PUT.
func (m *Mock) AttachNetworkInterface(_ context.Context, resourceGroup, name, vmID string) error {
	m.nicMu.Lock()
	defer m.nicMu.Unlock()

	var opErr error

	found := m.nics.Update(nicKey(resourceGroup, name), func(nic *nicData) *nicData {
		if nic.VirtualMachineID != "" && nic.VirtualMachineID != vmID {
			opErr = &driver.AzureNICInUseError{ResourceGroup: resourceGroup, Name: name, VMID: nic.VirtualMachineID}

			return nic
		}

		cp := *nic
		cp.VirtualMachineID = vmID

		return &cp
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "network interface %q not found in resource group %q", name, resourceGroup)
	}

	return opErr
}

// DetachNetworkInterface clears the NIC's virtualMachine back-reference, but
// only when it currently points at vmID. Detaching a NIC that is unattached,
// already deleted, or attached to a different VM is a no-op: a stale or
// duplicate detach must not disturb a real, current attachment.
func (m *Mock) DetachNetworkInterface(_ context.Context, resourceGroup, name, vmID string) error {
	m.nicMu.Lock()
	defer m.nicMu.Unlock()

	m.nics.Update(nicKey(resourceGroup, name), func(nic *nicData) *nicData {
		if nic.VirtualMachineID != vmID {
			return nic
		}

		cp := *nic
		cp.VirtualMachineID = ""

		return &cp
	})

	return nil
}

// ListNetworkInterfaces returns NICs in a resource group, or all when
// resourceGroup is empty (subscription-wide list).
func (m *Mock) ListNetworkInterfaces(_ context.Context, resourceGroup string) ([]driver.AzureNIC, error) {
	m.nicMu.RLock()
	defer m.nicMu.RUnlock()

	out := make([]driver.AzureNIC, 0)

	// SortedValues (not All) so list ordering is deterministic across calls,
	// matching real ARM list semantics.
	for _, nic := range m.nics.SortedValues() {
		if resourceGroup != "" && !strings.EqualFold(nic.ResourceGroup, resourceGroup) {
			continue
		}

		out = append(out, toAzureNIC(nic))
	}

	return out, nil
}

// resolveIPConfigs fills in a private IP for every Dynamic ipConfiguration by
// allocating the next free host from the referenced subnet's prefix, leaving
// Static configs' submitted address untouched. selfKey is excluded from the
// in-use scan so a re-PUT of the same NIC doesn't collide with its own IPs.
func (m *Mock) resolveIPConfigs(configs []driver.AzureIPConfig, selfKey string) ([]driver.AzureIPConfig, error) {
	out := make([]driver.AzureIPConfig, 0, len(configs))

	for i := range configs {
		cfg := configs[i]

		method := cfg.AllocationMethod
		if method == "" {
			method = allocationDynamic
		}

		cfg.AllocationMethod = method

		if method == allocationStatic {
			if cfg.PrivateIP == "" {
				return nil, cerrors.New(cerrors.InvalidArgument,
					"a Static ipConfiguration requires privateIPAddress")
			}

			if cfg.SubnetID != "" && m.usedPrivateIPs(cfg.SubnetID, selfKey)[cfg.PrivateIP] {
				return nil, cerrors.Newf(cerrors.InvalidArgument,
					"IP address %s is already allocated in subnet %s", cfg.PrivateIP, cfg.SubnetID)
			}

			out = append(out, cfg)

			continue
		}

		// Dynamic: allocate from the subnet prefix if one was resolved.
		if cfg.SubnetCIDR != "" && cfg.PrivateIP == "" {
			ip, err := m.allocatePrivateIP(cfg.SubnetID, cfg.SubnetCIDR, selfKey)
			if err != nil {
				return nil, err
			}

			cfg.PrivateIP = ip
		}

		out = append(out, cfg)
	}

	if err := enforcePrimary(out); err != nil {
		return nil, err
	}

	return out, nil
}

// keepDynamicIPs gives each Dynamic ipConfiguration of an update the private
// IP it already holds in the same subnet: Azure keeps a dynamic address for
// the life of the configuration, so an update does not move it, and an
// address it already holds is kept rather than checked against the current
// allocation rules.
func keepDynamicIPs(requested, current []driver.AzureIPConfig) []driver.AzureIPConfig {
	out := make([]driver.AzureIPConfig, len(requested))
	copy(out, requested)

	for i := range out {
		c := &out[i]
		if c.PrivateIP != "" || (c.AllocationMethod != "" && c.AllocationMethod != allocationDynamic) {
			continue
		}

		for j := range current {
			prev := current[j]
			if prev.Name == c.Name && prev.SubnetID == c.SubnetID && prev.PrivateIP != "" {
				c.PrivateIP = prev.PrivateIP
				break
			}
		}
	}

	return out
}

// enforcePrimary applies Azure's primary-ipConfiguration invariant to configs
// in place. A NIC with a single ipConfiguration always has it as primary,
// regardless of what the caller submitted: real Azure forces this rather
// than erroring or leaving it non-primary ("Each network interface is
// assigned one primary IP configuration": Microsoft Learn, Configure IP
// addresses for an Azure network interface). With more than one
// ipConfiguration, exactly one must already be marked primary ("A network
// interface can't have more than one Primary IP configuration": same
// source).
func enforcePrimary(configs []driver.AzureIPConfig) error {
	if len(configs) == 1 {
		configs[0].Primary = true

		return nil
	}

	count := 0

	for i := range configs {
		if configs[i].Primary {
			count++
		}
	}

	switch count {
	case 1:
		return nil
	case 0:
		return cerrors.New(cerrors.InvalidArgument, "one ipConfiguration must be marked primary")
	default:
		return cerrors.New(cerrors.InvalidArgument, "a network interface can have only one primary ipConfiguration")
	}
}

// allocatePrivateIP returns the lowest free host in cidr (past Azure's reserved
// addresses and short of the broadcast one) that no other NIC's
// ipConfiguration in the same subnet already holds.
func (m *Mock) allocatePrivateIP(subnetID, cidr, selfKey string) (string, error) {
	if _, _, err := net.ParseCIDR(cidr); err != nil {
		return "", cerrors.Newf(cerrors.InvalidArgument, "invalid subnet CIDR %q: %v", cidr, err)
	}

	ip := ipalloc.Azure.FirstFree(cidr, m.usedPrivateIPs(subnetID, selfKey))
	if ip == "" {
		return "", cerrors.Newf(cerrors.ResourceExhausted, "subnet %q has no free private IP", subnetID)
	}

	return ip, nil
}

// usedPrivateIPs collects the private IPs already assigned in subnetID across
// every stored NIC except the one being updated (selfKey).
func (m *Mock) usedPrivateIPs(subnetID, selfKey string) map[string]bool {
	used := make(map[string]bool)

	for key, nic := range m.nics.All() {
		if key == selfKey {
			continue
		}

		for i := range nic.IPConfigs {
			ipc := &nic.IPConfigs[i]
			if ipc.SubnetID == subnetID && ipc.PrivateIP != "" {
				used[ipc.PrivateIP] = true
			}
		}
	}

	return used
}

func toAzureNIC(n *nicData) driver.AzureNIC {
	configs := make([]driver.AzureIPConfig, len(n.IPConfigs))
	copy(configs, n.IPConfigs)

	// Deep-copy each ipConfiguration's backend-pool, inbound-NAT-rule and
	// application-security-group membership so a caller mutating the returned slice cannot reach back into
	// stored state.
	for i := range configs {
		configs[i].LBBackendPoolIDs = append([]string(nil), n.IPConfigs[i].LBBackendPoolIDs...)
		configs[i].LBInboundNatRuleIDs = append([]string(nil), n.IPConfigs[i].LBInboundNatRuleIDs...)
		configs[i].ASGIDs = append([]string(nil), n.IPConfigs[i].ASGIDs...)
	}

	return driver.AzureNIC{
		Name:                   n.Name,
		ResourceGroup:          n.ResourceGroup,
		Location:               n.Location,
		Tags:                   copyTags(n.Tags),
		IPConfigs:              configs,
		IPForwarding:           n.IPForwarding,
		NetworkSecurityGroupID: n.NetworkSecurityGroupID,
		MACAddress:             n.MACAddress,
		ResourceGUID:           n.ResourceGUID,
		ProvisioningState:      n.ProvisioningState,
		ETag:                   n.ETag,
		VirtualMachineID:       n.VirtualMachineID,
	}
}

// generateMAC returns a distinct locally-administered MAC under Azure's
// 00-0D-3A OUI prefix. The last three octets come from a hash of a unique id,
// so every NIC gets its own address (a plain counter's %08x string is a fixed
// length, which is why the octets must derive from the id's content, not len).
func generateMAC() string {
	h := fmt.Sprintf("%08x", fnvHash32(idgen.GenerateID("mac-")))

	return fmt.Sprintf("00-0D-3A-%s-%s-%s", h[0:2], h[2:4], h[4:6])
}

// generateGUID returns a distinct GUID-shaped identifier for resourceGuid
// fields, built by hex-slicing two hashes of unique ids (string slicing avoids
// any narrowing integer conversion).
func generateGUID() string {
	a := fmt.Sprintf("%016x", fnvHash64(idgen.GenerateID("guid-")))
	b := fmt.Sprintf("%016x", fnvHash64(idgen.GenerateID("guid2-")))
	hx := a + b

	return fmt.Sprintf("%s-%s-%s-%s-%s", hx[0:8], hx[8:12], hx[12:16], hx[16:20], hx[20:32])
}

func fnvHash32(s string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))

	return h.Sum32()
}

func fnvHash64(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))

	return h.Sum64()
}
