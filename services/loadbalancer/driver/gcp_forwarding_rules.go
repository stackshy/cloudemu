package driver

import "strings"

// Forwarding rule tags the Compute Engine API stamps on a rule. The provider
// reads them to lease an internal rule's IP in its subnetwork, and to refuse a
// second rule on the same IP, protocol and port.
const (
	GCPRuleSchemeTag     = "cloudemu:gcpFrScheme"
	GCPRuleIPAddressTag  = "cloudemu:gcpFrIPAddress"
	GCPRuleSubnetworkTag = "cloudemu:gcpFrSubnetwork"
	GCPRuleNameTag       = "cloudemu:gcpFrName"
	GCPRuleScopeTag      = "cloudemu:gcpFrScope"
	GCPRuleProjectTag    = "cloudemu:gcpFrProject"
	GCPRuleProtocolTag   = "cloudemu:gcpFrIPProtocol"
	GCPRulePortRangeTag  = "cloudemu:gcpFrPortRange"
	GCPRulePortsTag      = "cloudemu:gcpFrPorts" // JSON list

	GCPRuleNetworkTierTag = "cloudemu:gcpFrNetworkTier"
)

// SameGCPFingerprint compares two base64 fingerprints. gcloud sends one back in the
// URL-safe alphabet even when it received the standard one.
func SameGCPFingerprint(a, b string) bool {
	std := strings.NewReplacer("-", "+", "_", "/")
	return std.Replace(a) == std.Replace(b)
}

// GCPEndpointsKey is the reserved body member holding a group's endpoints.
const GCPEndpointsKey = "cloudemu:endpoints"
