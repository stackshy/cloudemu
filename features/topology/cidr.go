package topology

import (
	"net"

	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// anyAddress is the range of every IPv4 address.
const anyAddress = "0.0.0.0/0"

// ipInCIDR checks whether the given IP address is contained in the CIDR block.
func ipInCIDR(ip, cidr string) bool {
	if cidr == anyAddress {
		return true
	}

	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		return false
	}

	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}

	return network.Contains(parsed)
}

// cidrPrefixLen returns the prefix length of a CIDR block, or -1 on error.
func cidrPrefixLen(cidr string) int {
	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		return -1
	}

	ones, _ := network.Mask.Size()

	return ones
}

// findMatchingRoute finds the route with the longest prefix match for the
// destination IP. Returns nil if no route matches.
func findMatchingRoute(routes []netdriver.Route, destIP string) *netdriver.Route {
	var best *netdriver.Route

	bestPrefix := -1

	for i := range routes {
		r := &routes[i]
		if !ipInCIDR(destIP, r.DestinationCIDR) {
			continue
		}

		prefix := cidrPrefixLen(r.DestinationCIDR)
		if prefix > bestPrefix {
			bestPrefix = prefix
			best = r
		}
	}

	return best
}
