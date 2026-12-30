package driver

import (
	"context"
	"net"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Real ARM accepts a security-rule priority only in this range and rejects a
// duplicate priority within the same direction ("Azure network security
// groups overview", learn.microsoft.com/azure/virtual-network/network-security-groups-overview).
const (
	AzureMinSecurityRulePriority = 100
	AzureMaxSecurityRulePriority = 4096
)

// Reasons of the Azure network errors. ARM answers each with 400.
const (
	AzureReasonSecurityRuleInvalidPriority = "SecurityRuleInvalidPriority"
	AzureReasonSecurityRuleConflict        = "SecurityRuleConflict"
	// AzureReasonVnetAddressSpacesOverlap has an AzureOverlappingPrefixes detail.
	AzureReasonVnetAddressSpacesOverlap = "VnetAddressSpacesOverlap"
	// AzureReasonNICInUse has an AzureNICHolder detail.
	AzureReasonNICInUse = "NicInUse"
	// AzureReasonNICNotFound says that a VM names a network interface that does not exist.
	AzureReasonNICNotFound = "NetworkInterfaceNotFound"
)

// AzureReservedSecurityRuleNames are the six default rules every NSG carries;
// a custom rule cannot take one of their names.
func AzureReservedSecurityRuleNames() []string {
	return []string{
		"AllowVnetInBound", "AllowAzureLoadBalancerInBound", "DenyAllInBound",
		"AllowVnetOutBound", "AllowInternetOutBound", "DenyAllOutBound",
	}
}

// AzureOverlappingPrefixes is the detail of an
// AzureReasonVnetAddressSpacesOverlap error.
type AzureOverlappingPrefixes struct {
	Prefixes []string
}

// ValidateAzureNSGRule checks the values of rule (priority, reserved default
// names, protocol, direction, access and ports) and that no other rule of its
// NSG has the same priority and direction.
func ValidateAzureNSGRule(rule *AzureNSGRule, siblings []AzureNSGRule) error {
	if rule.Priority < AzureMinSecurityRulePriority || rule.Priority > AzureMaxSecurityRulePriority {
		return cerrors.NewReasonf(cerrors.InvalidArgument, AzureReasonSecurityRuleInvalidPriority,
			"Security rule has invalid Priority. Value provided: %d Allowed range %d-%d.",
			rule.Priority, AzureMinSecurityRulePriority, AzureMaxSecurityRulePriority)
	}

	for _, reserved := range AzureReservedSecurityRuleNames() {
		if rule.Name == reserved {
			return cerrors.Newf(cerrors.InvalidArgument,
				"security rule name %q conflicts with a reserved default security rule", rule.Name)
		}
	}

	if err := validateAzureNSGValues(rule); err != nil {
		return err
	}

	for i := range siblings {
		sib := &siblings[i]
		if sib.Name != rule.Name && strings.EqualFold(sib.Direction, rule.Direction) && sib.Priority == rule.Priority {
			return cerrors.NewReason(cerrors.InvalidArgument, AzureReasonSecurityRuleConflict, "Security rule "+rule.Name+
				" conflicts with rule "+sib.Name+". Rules cannot have the same Priority and Direction. To learn more, see aka.ms/nsgrules.")
		}
	}

	return nil
}

// validateAzureNSGValues refuses a protocol, direction, access or port range
// that ARM does not know. Letter case is ignored, and an omitted value passes.
func validateAzureNSGValues(rule *AzureNSGRule) error {
	fields := []struct {
		name, value string
		allowed     []string
	}{
		{"protocol", rule.Protocol, []string{"Tcp", "Udp", "Icmp", "Esp", "Ah", "*"}},
		{"direction", rule.Direction, []string{"Inbound", "Outbound"}},
		{"access", rule.Access, []string{"Allow", "Deny"}},
	}

	for _, f := range fields {
		known := func(a string) bool { return strings.EqualFold(a, f.value) }
		if f.value != "" && !slices.ContainsFunc(f.allowed, known) {
			return cerrors.Newf(cerrors.InvalidArgument, "Security rule %s has invalid %s %q. Allowed values: %s.",
				rule.Name, f.name, f.value, strings.Join(f.allowed, ", "))
		}
	}

	ports := []string{rule.SourcePortRange, rule.DestinationPortRange}
	ports = append(ports, rule.SourcePortRanges...)
	ports = append(ports, rule.DestinationPortRanges...)

	for _, p := range ports {
		if _, _, ok := ParsePortRange(p); !ok {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Security rule %s has invalid port range %q. Use *, a port from 0 to %d, or a range from low to high.",
				rule.Name, p, maxPacketPort)
		}
	}

	return nil
}

// ValidateAzureNSGRules checks every rule of an NSG against the others.
func ValidateAzureNSGRules(rules []AzureNSGRule) error {
	for i := range rules {
		if err := ValidateAzureNSGRule(&rules[i], rules); err != nil {
			return err
		}
	}

	return nil
}

// OverlappingAzurePrefixes returns the prefixes of local that overlap a
// prefix of remote.
func OverlappingAzurePrefixes(local, remote []string) []string {
	var out []string

	for _, l := range local {
		_, ln, err := net.ParseCIDR(l)
		if err != nil {
			continue
		}

		for _, rm := range remote {
			if _, rn, rerr := net.ParseCIDR(rm); rerr == nil && (ln.Contains(rn.IP) || rn.Contains(ln.IP)) {
				out = append(out, l)
				break
			}
		}
	}

	return out
}

// AzureDefaultNSGRules returns the six rules of every network security group,
// which a caller can neither change nor remove.
func AzureDefaultNSGRules() []AzureNSGRule {
	const (
		in, out, allow, deny = "Inbound", "Outbound", "Allow", "Deny"
		anything, vnet       = "*", AzureTagVirtualNetwork

		allowNetwork, allowSpecial, denyAll = 65000, 65001, 65500
	)

	rule := func(name string, priority int, direction, access, src, dst string) AzureNSGRule {
		return AzureNSGRule{
			Name: name, Priority: priority, Direction: direction, Access: access, Protocol: anything,
			SourceAddressPrefix: src, DestinationAddressPrefix: dst, SourcePortRange: anything, DestinationPortRange: anything,
		}
	}

	return []AzureNSGRule{
		rule("AllowVnetInBound", allowNetwork, in, allow, vnet, vnet),
		rule("AllowAzureLoadBalancerInBound", allowSpecial, in, allow, "AzureLoadBalancer", anything),
		rule("DenyAllInBound", denyAll, in, deny, anything, anything),
		rule("AllowVnetOutBound", allowNetwork, out, allow, vnet, vnet),
		rule("AllowInternetOutBound", allowSpecial, out, allow, anything, "Internet"),
		rule("DenyAllOutBound", denyAll, out, deny, anything, anything),
	}
}

// AzureTagVirtualNetwork is the service tag of a virtual network's address space
// and that of its peers.
const AzureTagVirtualNetwork = "VirtualNetwork"

// AzureEffectiveNSG is a network security group that applies to a network
// interface, through the interface or through its subnet.
type AzureEffectiveNSG struct {
	ID string
	// SubnetID is the ARM id of the subnet the group is on, "" for a group on the
	// interface.
	SubnetID string
	// Rules are the caller's rules; AzureDefaultNSGRules apply after them.
	Rules []AzureNSGRule
}

// AzureSecurityGroupLinks is implemented by the Azure networking provider.
type AzureSecurityGroupLinks interface {
	// SetAzureSubnetNSG puts the group with ARM id nsgID on a subnet; "" removes it.
	SetAzureSubnetNSG(ctx context.Context, subnetID, nsgID string) error
	ListAzureEffectiveNSGs(ctx context.Context, resourceGroup, name string) ([]AzureEffectiveNSG, error)
}

// AzureReferenceID returns the id of an optional reference, "" for none. Azure
// refuses a reference that is given without an id, with the message malformed.
func AzureReferenceID(id *string, malformed string) (string, error) {
	if id == nil {
		return "", nil
	}

	if *id == "" {
		return "", cerrors.New(cerrors.InvalidArgument, malformed)
	}

	return *id, nil
}
