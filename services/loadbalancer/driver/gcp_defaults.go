package driver

import "cmp"

// GCPRuleNetworkTierTag holds the networkTier of a forwarding rule.
const GCPRuleNetworkTierTag = "cloudemu:gcpFrNetworkTier"

// GCPScopeOrGlobal returns the scope of a resource. One made through the portable
// API has none and is global.
func GCPScopeOrGlobal(scope string) string { return cmp.Or(scope, "global") }

// GCPProtocolOrDefault returns the protocol of a forwarding rule, by default TCP.
func GCPProtocolOrDefault(protocol string) string { return cmp.Or(protocol, "TCP") }

// GCPNetworkTierOf returns the network tier in the tags of a forwarding rule.
func GCPNetworkTierOf(tags map[string]string) string {
	return cmp.Or(tags[GCPRuleNetworkTierTag], "PREMIUM")
}
