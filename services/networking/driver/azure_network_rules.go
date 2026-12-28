package driver

import (
	"net"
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

// ValidateAzureNSGRule checks rule against the other rules of its NSG: the
// priority range, the reserved default names, and no other rule with the same
// priority and direction.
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

	for i := range siblings {
		sib := &siblings[i]
		if sib.Name != rule.Name && strings.EqualFold(sib.Direction, rule.Direction) && sib.Priority == rule.Priority {
			return cerrors.NewReason(cerrors.InvalidArgument, AzureReasonSecurityRuleConflict, "Security rule "+rule.Name+
				" conflicts with rule "+sib.Name+". Rules cannot have the same Priority and Direction. To learn more, see aka.ms/nsgrules.")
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
