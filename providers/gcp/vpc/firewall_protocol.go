package vpc

import (
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const maxIPProtocolNumber = 255

// firewallProtocols are the protocol names a rule may use; any other protocol is
// written as its IANA number.
// https://cloud.google.com/firewall/docs/firewalls#protocols_and_ports
func firewallProtocols() []string {
	return []string{"tcp", "udp", "icmp", "esp", "ah", "sctp", "ipip", "all"}
}

// checkFirewallProtocols checks the protocol of every entry of an allowed or
// denied list.
func checkFirewallProtocols(field string, rules []driver.GCPFirewallRule) error {
	for i := range rules {
		p := rules[i].Protocol
		if slices.Contains(firewallProtocols(), strings.ToLower(p)) {
			continue
		}

		if n, err := strconv.Atoi(p); err == nil && n >= 0 && n <= maxIPProtocolNumber {
			continue
		}

		return invalidField(field+"["+strconv.Itoa(i)+"].IPProtocol", p, "Invalid value for IPProtocol.")
	}

	return nil
}
