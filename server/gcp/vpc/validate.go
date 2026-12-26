package vpc

import (
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	maxResourceNameLen = 63
	minNetworkMTU      = 1300
	maxNetworkMTU      = 8896
	maxRoutePriority   = 65535
	maxFwPriority      = 65535
	nameRegexText      = "(?:[a-z](?:[-a-z0-9]{0,61}[a-z0-9])?)"
)

// validResourceName reports whether name matches the RFC1035 label pattern
// every compute resource name must satisfy: 1-63 characters, a lowercase
// letter first, then lowercase letters, digits and dashes, not ending in a dash.
func validResourceName(name string) bool {
	if name == "" || len(name) > maxResourceNameLen || name[len(name)-1] == '-' {
		return false
	}

	for i := 0; i < len(name); i++ {
		if !labelChar(name[i], i == 0) {
			return false
		}
	}

	return true
}

// labelChar reports whether c may appear at its position of a label: a
// lowercase letter anywhere, a digit or dash after the first character.
func labelChar(c byte, first bool) bool {
	if c >= 'a' && c <= 'z' {
		return true
	}

	return !first && (c == '-' || (c >= '0' && c <= '9'))
}

// writeInvalidField answers 400 invalid in the wording compute uses for a
// rejected field value.
func writeInvalidField(w http.ResponseWriter, field, value, detail string) {
	msg := "Invalid value for field '" + field + "': '" + value + "'."
	if detail != "" {
		msg += " " + detail
	}

	gcprest.WriteError(w, http.StatusBadRequest, "invalid", msg)
}

// checkResourceName writes the real name-validation error and returns false
// when name is not a valid compute resource name. An empty name keeps the
// existing "name required" answer.
func checkResourceName(w http.ResponseWriter, name string) bool {
	if name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "name required")
		return false
	}

	if !validResourceName(name) {
		writeInvalidField(w, "resource.name", name, "Must be a match of regex '"+nameRegexText+"'")
		return false
	}

	return true
}

// parseCIDR parses an IPv4 or IPv6 range and requires the address to be the
// network address of its prefix, as compute does for every range field.
func parseCIDR(s string) (*net.IPNet, bool) {
	ip, n, err := net.ParseCIDR(s)
	if err != nil || !ip.Equal(n.IP) {
		return nil, false
	}

	return n, true
}

// cidrsOverlap reports whether two ranges share any address.
func cidrsOverlap(a, b *net.IPNet) bool {
	return a.Contains(b.IP) || b.Contains(a.IP)
}

// checkNotLegacyNetwork rejects an insert with IPv4Range, the field that asks
// for a legacy network: Google Cloud no longer creates those.
func checkNotLegacyNetwork(w http.ResponseWriter, req *networkRequest) bool {
	if req.IPv4Range == "" {
		return true
	}

	writeInvalidField(w, "resource.IPv4Range", req.IPv4Range,
		"Legacy networks can no longer be created. Set autoCreateSubnetworks to create a VPC network.")

	return false
}

// checkNetworkFields validates the network body fields shared by insert and
// patch: mtu range and routing mode.
func checkNetworkFields(w http.ResponseWriter, req *networkRequest) bool {
	if req.Mtu != 0 && (req.Mtu < minNetworkMTU || req.Mtu > maxNetworkMTU) {
		writeInvalidField(w, "resource.mtu", strconv.Itoa(int(req.Mtu)), "Must be between 1300 and 8896.")
		return false
	}

	if req.RoutingConfig != nil {
		switch req.RoutingConfig.RoutingMode {
		case "", "REGIONAL", "GLOBAL":
		default:
			writeInvalidField(w, "resource.routingConfig.routingMode", req.RoutingConfig.RoutingMode,
				"Must be REGIONAL or GLOBAL.")

			return false
		}
	}

	switch req.NetworkFirewallPolicyEnforcementOrder {
	case "", defaultFwPolicyOrder, beforeFwPolicyOrder:
	default:
		writeInvalidField(w, "resource.networkFirewallPolicyEnforcementOrder",
			req.NetworkFirewallPolicyEnforcementOrder,
			"Must be BEFORE_CLASSIC_FIREWALL or AFTER_CLASSIC_FIREWALL.")

		return false
	}

	return true
}

// checkFirewallNetworkUnchanged rejects a patch or update that tries to point
// a firewall rule at a different network; network is immutable after insert.
func checkFirewallNetworkUnchanged(w http.ResponseWriter, project, current, requested string) bool {
	if requested == "" {
		return true
	}

	if lastSegment(requested) == lastSegment(current) &&
		refProject(requested, project) == refProject(current, project) {
		return true
	}

	writeInvalidField(w, "resource.network", requested,
		"The network of a firewall rule cannot be changed.")

	return false
}

// checkFirewallInsert validates the body of a firewall insert.
func checkFirewallInsert(w http.ResponseWriter, req *firewallRequest) bool {
	return checkResourceName(w, req.Name) && checkFirewallFields(w, req) &&
		checkFirewallRules(w, req.Allowed, req.Denied)
}

// checkFirewallFields validates the fields of a firewall body that need no
// lookup: direction, priority, the source and destination ranges and the ports.
func checkFirewallFields(w http.ResponseWriter, req *firewallRequest) bool {
	switch req.Direction {
	case "", directionIngress, directionEgress:
	default:
		writeInvalidField(w, "resource.direction", req.Direction, "Must be INGRESS or EGRESS.")
		return false
	}

	if req.Priority != nil && (*req.Priority < 0 || *req.Priority > maxFwPriority) {
		writeInvalidField(w, "resource.priority", strconv.Itoa(*req.Priority), "Must be between 0 and 65535.")
		return false
	}

	return checkFirewallRanges(w, "resource.sourceRanges", req.SourceRanges) &&
		checkFirewallRanges(w, "resource.destinationRanges", req.DestinationRanges) &&
		checkFirewallPorts(w, "resource.allowed", req.Allowed) &&
		checkFirewallPorts(w, "resource.denied", req.Denied)
}

// checkFirewallPorts requires every port of an allowed or denied list to be a
// port number or a range of them.
func checkFirewallPorts(w http.ResponseWriter, field string, rules []firewallRule) bool {
	for i := range rules {
		for j, port := range rules[i].Ports {
			if !validPortRange(port) {
				writeInvalidField(w, field+"["+strconv.Itoa(i)+"].ports["+strconv.Itoa(j)+"]", port,
					"Must be a port number between 0 and 65535 or a range of them.")

				return false
			}
		}
	}

	return true
}

// validPortRange reports whether s is a port ("22") or an ascending port range
// ("80-90").
func validPortRange(s string) bool {
	const portBits = 16

	first, last, isRange := strings.Cut(s, "-")
	if !isRange {
		last = first
	}

	from, err := strconv.ParseUint(first, 10, portBits)
	if err != nil {
		return false
	}

	to, err := strconv.ParseUint(last, 10, portBits)

	return err == nil && from <= to
}

// checkFirewallRanges requires every entry of a firewall range list to be an
// IPv4 or IPv6 CIDR range.
func checkFirewallRanges(w http.ResponseWriter, field string, ranges []string) bool {
	for i, s := range ranges {
		if _, _, err := net.ParseCIDR(s); err != nil {
			writeInvalidField(w, field+"["+strconv.Itoa(i)+"]", s, "Must be a CIDR range.")
			return false
		}
	}

	return true
}

// checkFirewallDirectionUnchanged rejects a patch or update that tries to flip
// the direction of a firewall rule; direction is immutable after insert.
func checkFirewallDirectionUnchanged(w http.ResponseWriter, current, requested string) bool {
	if requested == "" || requested == current {
		return true
	}

	writeInvalidField(w, "resource.direction", requested,
		"The direction of a firewall rule cannot be changed.")

	return false
}

// checkFirewallRules requires exactly one of allowed and denied.
func checkFirewallRules(w http.ResponseWriter, allowed, denied []firewallRule) bool {
	if (len(allowed) == 0) == (len(denied) == 0) {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"Invalid value for field 'resource.allowed': ''. Exactly one of allowed or denied must be specified.")

		return false
	}

	return true
}
