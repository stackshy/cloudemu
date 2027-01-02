package vnet

import (
	"cmp"
	"context"
	"fmt"
	"hash/fnv"
	"net"
	"net/netip"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	pddriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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

	// Subscription is the subscription of the resource group.
	Subscription string
}

// nicKey composes the store key from the ARM addressing pair. Resource-group
// names are case-insensitive in Azure, so it is lower-cased; the interface name
// is preserved as-is.
func nicKey(sub, resourceGroup, name string) string {
	return scope.ARMKey(sub, groupKey(resourceGroup, name))
}

// CreateOrUpdateNetworkInterface creates a NIC or updates it in place. It is
// idempotent by (resourceGroup, name): a second PUT to the same pair updates
// the existing interface rather than creating a duplicate, matching ARM.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateNetworkInterface(
	ctx context.Context, resourceGroup, name string, cfg driver.AzureNICConfig,
) (*driver.AzureNIC, error) {
	if resourceGroup == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "resource group is required")
	}

	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "network interface name is required")
	}

	requested, err := m.resolveNICRefs(ctx, resourceGroup, name, &cfg)
	if err != nil {
		return nil, err
	}

	if lbErr := m.checkLoadBalancerRefs(ctx, requested); lbErr != nil {
		return nil, lbErr
	}

	m.nicMu.Lock()
	defer m.nicMu.Unlock()

	sub := m.subOf(ctx, m.nics, groupKey(resourceGroup, name))
	key := nicKey(sub, resourceGroup, name)
	existing, isUpdate := m.nics.Get(key)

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
		Subscription:           sub,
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

// resolveNICRefs checks what a network interface refers to and returns the ip
// configurations with the range of their subnet filled in.
func (m *Mock) resolveNICRefs(ctx context.Context, rg, name string, cfg *driver.AzureNICConfig) ([]driver.AzureIPConfig, error) {
	out := make([]driver.AzureIPConfig, 0, len(cfg.IPConfigs))

	for i := range cfg.IPConfigs {
		c := cfg.IPConfigs[i]

		if c.SubnetID != "" {
			prefixes, err := m.referencedSubnetPrefixes(ctx, c.SubnetID)
			if err != nil {
				return nil, err
			}

			if err := checkStaticIP(&c, prefixes); err != nil {
				return nil, err
			}

			c.SubnetCIDR = prefixes[0]
		}

		if c.PublicIPID != "" {
			if err := m.checkNICPublicIP(ctx, rg, name, c.PublicIPID); err != nil {
				return nil, err
			}
		}

		out = append(out, c)
	}

	return out, m.checkNICSecurityGroup(ctx, cfg.NetworkSecurityGroupID)
}

// checkStaticIP refuses a Static address that Azure can't assign: one outside
// the subnet's ranges, or one of the five addresses it reserves in each. An
// IPv6 address passes, since only IPv4 ranges are modeled.
func checkStaticIP(c *driver.AzureIPConfig, prefixes []string) error {
	if c.AllocationMethod != allocationStatic || c.PrivateIP == "" || prefixes[0] == "" {
		return nil
	}

	if ip, err := netip.ParseAddr(c.PrivateIP); err == nil && ip.Is6() && !ip.Is4In6() {
		return nil
	}

	if slices.ContainsFunc(prefixes, func(cidr string) bool { return ipalloc.Azure.Usable(cidr, c.PrivateIP) }) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"private IP address %s is outside subnet range %s or reserved by Azure", c.PrivateIP, strings.Join(prefixes, ","))
}

// referencedSubnetPrefixes returns the ranges of the subnet an ip configuration
// names by its ARM id, or by the driver id a library caller holds. The first
// one is the range that Dynamic addresses come from.
func (m *Mock) referencedSubnetPrefixes(ctx context.Context, id string) ([]string, error) {
	if s, ok := m.subnets.Get(id); ok {
		return subnetPrefixes(s.CIDRBlock, s.Tags), nil
	}

	ref, ok := driver.ParseAzureResourceID(id)
	if !ok || ref.Type != typeVirtualNetworks || ref.Child != typeSubnets {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "malformed subnet id %q", id)
	}

	vnet, err := m.FindAzureVNet(m.refCtx(ctx, &ref), "", ref.Name)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "ipConfiguration references vnet %q which does not exist", ref.Name)
	}

	subnet, err := m.FindAzureSubnet(ctx, vnet.ID, ref.ChildName)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"ipConfiguration references subnet %q which does not exist in vnet %q", ref.ChildName, ref.Name)
	}

	return subnetPrefixes(subnet.CIDRBlock, subnet.Tags), nil
}

// subnetPrefixes returns the subnet's own range, then the others that a
// subnet with several addressPrefixes keeps in its tags.
func subnetPrefixes(cidr string, tags map[string]string) []string {
	prefixes := []string{cidr}

	for _, p := range strings.Split(tags[armSubnetPrefixesTag], ",") {
		if p != "" && p != cidr {
			prefixes = append(prefixes, p)
		}
	}

	return prefixes
}

// checkNICPublicIP refuses a public IP that does not exist or that another
// resource holds: Azure binds one to a single owner.
func (m *Mock) checkNICPublicIP(ctx context.Context, rg, nic, id string) error {
	ref, ok := driver.ParseAzureResourceID(id)
	if !ok || ref.Type != typePublicIPs {
		return cerrors.Newf(cerrors.InvalidArgument, "malformed public IP id %q", id)
	}

	pip, err := m.FindAzurePublicIP(m.refCtx(ctx, &ref), ref.ResourceGroup, ref.Name)
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "ipConfiguration references public IP %q which does not exist", ref.Name)
	}

	if owner := m.publicIPOwner(id, pip.AllocationID, nicKey(m.subOf(ctx, m.nics, groupKey(rg, nic)), rg, nic), ""); owner != "" {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodePublicIPAddressCannotBeAssignedToMultipleIPConfigs,
			"public IP %q is already associated with %s", id, owner)
	}

	return nil
}

func (m *Mock) checkNICSecurityGroup(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}

	ref, ok := driver.ParseAzureResourceID(id)
	if !ok || ref.Type != resourceTypeNSG {
		return cerrors.New(cerrors.InvalidArgument, "malformed networkSecurityGroup id")
	}

	_, err := m.FindAzureNSG(m.refCtx(ctx, &ref), ref.ResourceGroup, ref.Name)

	return err
}

// publicIPOwner names the network interface or NAT gateway that holds a public
// IP, leaving out the one that is being written, or returns "".
func (m *Mock) publicIPOwner(id, allocationID, selfNIC, selfNAT string) string {
	for _, nic := range m.nics.SortedValues() {
		if strings.EqualFold(nicKey(nic.Subscription, nic.ResourceGroup, nic.Name), selfNIC) {
			continue
		}

		for i := range nic.IPConfigs {
			if strings.EqualFold(nic.IPConfigs[i].PublicIPID, id) {
				return `network interface "` + nic.Name + `"`
			}
		}
	}

	for _, gw := range m.natGateways.SortedValues() {
		if gw.ID != selfNAT && strings.EqualFold(gw.AllocationID, allocationID) {
			return `NAT gateway "` + gw.Tags[tagNATGatewayName] + `"`
		}
	}

	return ""
}

// GetNetworkInterface returns the NIC identified by (resourceGroup, name).
func (m *Mock) GetNetworkInterface(ctx context.Context, resourceGroup, name string) (*driver.AzureNIC, error) {
	m.nicMu.RLock()
	defer m.nicMu.RUnlock()

	nic, ok := m.nics.Get(nicKey(m.subOf(ctx, m.nics, groupKey(resourceGroup, name)), resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "network interface %q not found in resource group %q", name, resourceGroup)
	}

	out := toAzureNIC(nic)

	return &out, nil
}

// DeleteNetworkInterface removes a NIC. A NIC attached to a VM cannot be
// deleted, matching ARM's 400 NicInUse.
//
//cloudemu:operation arm
func (m *Mock) DeleteNetworkInterface(ctx context.Context, resourceGroup, name string) (err error) {
	sub := m.subOf(ctx, m.nics, groupKey(resourceGroup, name))
	defer m.Extensions().Deleted(ctx, &err, sub, resourceGroup, "Microsoft.Network/networkInterfaces", name)

	m.nicMu.Lock()
	defer m.nicMu.Unlock()

	key := nicKey(sub, resourceGroup, name)

	nic, ok := m.nics.Get(key)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "network interface %q not found in resource group %q", name, resourceGroup)
	}

	if nic.VirtualMachineID != "" {
		return driver.AzureNICInUse(driver.AzureNICHolder{ResourceGroup: resourceGroup, Name: name, VMID: nic.VirtualMachineID})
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
func (m *Mock) AttachNetworkInterface(ctx context.Context, resourceGroup, name, vmID string) error {
	m.nicMu.Lock()
	defer m.nicMu.Unlock()

	var opErr error

	found := m.nics.Update(nicKey(m.subOf(ctx, m.nics, groupKey(resourceGroup, name)), resourceGroup, name), func(nic *nicData) *nicData {
		if nic.VirtualMachineID != "" && nic.VirtualMachineID != vmID {
			opErr = driver.AzureNICInUse(driver.AzureNICHolder{ResourceGroup: resourceGroup, Name: name, VMID: nic.VirtualMachineID})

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
// duplicate detach must not disturb a real, current attachment. In a call that
// names no subscription vmID says which NIC of that group and name is meant.
func (m *Mock) DetachNetworkInterface(ctx context.Context, resourceGroup, name, vmID string) error {
	m.nicMu.Lock()
	defer m.nicMu.Unlock()

	for _, key := range m.nics.Keys() {
		if sub, local, ok := scope.Split(key); !ok || local != groupKey(resourceGroup, name) || !scope.Lists(ctx, sub) {
			continue
		}

		m.nics.Update(key, func(nic *nicData) *nicData {
			if nic.VirtualMachineID != vmID {
				return nic
			}

			cp := *nic
			cp.VirtualMachineID = ""

			return &cp
		})
	}

	return nil
}

// ListNetworkInterfaces returns NICs in a resource group, or all when
// resourceGroup is empty (subscription-wide list).
func (m *Mock) ListNetworkInterfaces(ctx context.Context, resourceGroup string) ([]driver.AzureNIC, error) {
	m.nicMu.RLock()
	defer m.nicMu.RUnlock()

	out := make([]driver.AzureNIC, 0)

	// SortedValues (not All) so list ordering is deterministic across calls,
	// matching real ARM list semantics.
	for _, nic := range m.nics.SortedValues() {
		if resourceGroup != "" && !strings.EqualFold(nic.ResourceGroup, resourceGroup) || !scope.Lists(ctx, nic.Subscription) {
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
		Subscription:           n.Subscription,
		Location:               cmp.Or(n.Location, defaultLocation),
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
	// Azure returns the whole address in upper case (AZ-052), so the hex
	// digits of the hash are formatted with %X, not %x.
	h := fmt.Sprintf("%08X", fnvHash32(idgen.GenerateID("mac-")))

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

// LoadBalancers is what a network interface checks its backend pool and
// inbound NAT rule references against.
type LoadBalancers interface {
	GetAzureLoadBalancer(ctx context.Context, rg, name string) (*lbdriver.AzureLoadBalancer, error)
}

// PrivateDNS is where a private endpoint's DNS zone groups keep their records.
type PrivateDNS interface {
	GetPrivateZone(ctx context.Context, rg, name string) (*pddriver.PrivateZone, error)
	CreateOrUpdateRecordSet(ctx context.Context, rg, zone, recordType, name string,
		rs pddriver.RecordSet) (stored *pddriver.RecordSet, created bool, err error)
	DeleteRecordSet(ctx context.Context, rg, zone, recordType, name string) error
	// ListPrivateZones and ListVirtualNetworkLinks enumerate the zone links
	// a virtual network delete cascades to; DeleteVirtualNetworkLink
	// removes one link.
	ListPrivateZones(ctx context.Context, rg string) ([]pddriver.PrivateZone, error)
	ListVirtualNetworkLinks(ctx context.Context, rg, zone string) ([]pddriver.VirtualNetworkLink, error)
	DeleteVirtualNetworkLink(ctx context.Context, rg, zone, name string) error
}

// VMPower is where effective routes read the power state of the virtual
// machine a network interface is attached to.
type VMPower interface {
	DescribeInstances(ctx context.Context, instanceIDs []string, filters []computedriver.DescribeFilter,
		opts ...computedriver.DescribeInstancesOptions) ([]computedriver.Instance, error)
}

// SetLoadBalancers wires the load balancers in. Without them a network
// interface's load balancer references are stored unchecked.
func (m *Mock) SetLoadBalancers(l LoadBalancers) {
	m.loadBalancers = l
}

// SetPrivateDNS wires the private DNS zones in. Without them a DNS zone group
// is stored but writes no records.
func (m *Mock) SetPrivateDNS(p PrivateDNS) {
	m.privateDNS = p
}

// SetVMPower wires the virtual machines in. Without them every attached
// network interface has effective routes.
func (m *Mock) SetVMPower(v VMPower) {
	m.vmPower = v
}

// Tags the ARM wire handlers store resource names under. They mirror the
// server/azure constants: a provider must not depend on the server layer.
const (
	armVNetNameTag         = "cloudemu:azureNetName"
	armVNetRGTag           = "cloudemu:azureVNetResourceGroup"
	armSubnetNameTag       = "cloudemu:azureSubnet"
	armSubnetRouteTableTag = "cloudemu:azureSubnetRouteTable"
	armSubnetPrefixesTag   = "cloudemu:azureSubnetPrefixes"
	armRouteTableNameTag   = "cloudemu:azureRouteTableName"
	armRouteTableRGTag     = "cloudemu:azureRouteTableResourceGroup"
	armVMNameTag           = "cloudemu:azureName"
)

// The load balancer children an ipConfiguration can join.
const (
	lbChildPools    = "backendAddressPools"
	lbChildNatRules = "inboundNatRules"
)

// checkLoadBalancerRefs refuses an ipConfiguration that joins a backend pool
// or an inbound NAT rule that does not exist.
func (m *Mock) checkLoadBalancerRefs(ctx context.Context, configs []driver.AzureIPConfig) error {
	if m.loadBalancers == nil {
		return nil
	}

	for i := range configs {
		for _, id := range configs[i].LBBackendPoolIDs {
			if err := m.checkLoadBalancerRef(ctx, lbChildPools, id); err != nil {
				return err
			}
		}

		for _, id := range configs[i].LBInboundNatRuleIDs {
			if err := m.checkLoadBalancerRef(ctx, lbChildNatRules, id); err != nil {
				return err
			}
		}
	}

	return nil
}

func (m *Mock) checkLoadBalancerRef(ctx context.Context, child, id string) error {
	ref, ok := driver.ParseAzureResourceID(id)
	if !ok || !strings.EqualFold(ref.Type, "loadBalancers") || !strings.EqualFold(ref.Child, child) {
		return cerrors.Newf(cerrors.InvalidArgument, "malformed loadBalancer %s id %q", child, id)
	}

	lb, err := m.loadBalancers.GetAzureLoadBalancer(m.refCtx(ctx, &ref), ref.ResourceGroup, ref.Name)
	if err != nil || !hasLBChild(lb, child, ref.ChildName) {
		return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeInvalidResourceReference,
			"Resource %s referenced by resource was not found.", id)
	}

	return nil
}

func hasLBChild(lb *lbdriver.AzureLoadBalancer, child, name string) bool {
	if child == lbChildPools {
		for _, p := range lb.BackendPools {
			if strings.EqualFold(p, name) {
				return true
			}
		}

		return false
	}

	for i := range lb.NatRules {
		if strings.EqualFold(lb.NatRules[i].Name, name) {
			return true
		}
	}

	return false
}

// stoppedVM reports whether vmID names a virtual machine that is not running.
// An id that names no known virtual machine is not stopped: deleting a VM
// detaches its network interfaces, so only a caller that attached the
// interface itself has one.
func (m *Mock) stoppedVM(ctx context.Context, vmID string) bool {
	ref, ok := driver.ParseAzureResourceID(vmID)
	if m.vmPower == nil || !ok {
		return false
	}

	vms, err := m.vmPower.DescribeInstances(ctx, nil, nil)
	if err != nil {
		return false
	}

	for i := range vms {
		if vms[i].State == computedriver.StateTerminated || !strings.EqualFold(vms[i].ResourceGroup, ref.ResourceGroup) ||
			!strings.EqualFold(cmp.Or(vms[i].Tags[armVMNameTag], vms[i].ID), ref.Name) {
			continue
		}

		return cmp.Or(vms[i].PowerState, vms[i].State) != computedriver.StateRunning
	}

	return false
}

// subnetByID resolves a subnet and its virtual network from the subnet's ARM
// id, or from the driver id a library caller holds.
func (m *Mock) subnetByID(id string) (sub *subnetData, vnet *vpcData, ok bool) {
	if s, found := m.subnets.Get(id); found {
		v, vok := m.vpcs.Get(s.VPCID)

		return s, v, vok
	}

	ref, parsed := driver.ParseAzureResourceID(id)
	if !parsed || !strings.EqualFold(ref.Type, "virtualNetworks") || !strings.EqualFold(ref.Child, "subnets") {
		return nil, nil, false
	}

	for _, s := range m.subnets.SortedValues() {
		if s.Tags[armSubnetNameTag] != ref.ChildName {
			continue
		}

		v, vok := m.vpcs.Get(s.VPCID)
		if vok && v.Tags[armVNetNameTag] == ref.Name && strings.EqualFold(v.Tags[armVNetRGTag], ref.ResourceGroup) &&
			m.reaches(ref.Subscription, v.Subscription) {
			return s, v, true
		}
	}

	return nil, nil, false
}
