package loadbalancer

import (
	"cmp"
	"encoding/json"
	"maps"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// tierPremium is the networkTier of a rule that names none.
const tierPremium = "PREMIUM"

// portRange is an inclusive range of ports.
type portRange struct{ from, to int }

// rulePorts are the ports a rule with tags receives: its ports list, else its
// portRange, else all of them.
func rulePorts(tags map[string]string) []portRange {
	var specs []string
	if json.Unmarshal([]byte(tags[driver.GCPRulePortsTag]), &specs) != nil || len(specs) == 0 {
		specs = []string{tags[driver.GCPRulePortRangeTag]}
	}

	out := make([]portRange, 0, len(specs))

	for _, spec := range specs {
		low, high, isRange := strings.Cut(spec, "-")
		if !isRange {
			high = low
		}

		from, errFrom := strconv.Atoi(low)
		to, errTo := strconv.Atoi(high)

		if errFrom != nil || errTo != nil {
			return []portRange{{0, maxPort}}
		}

		out = append(out, portRange{from, to})
	}

	return out
}

// fillRuleDefaults sets the IPProtocol and the networkTier a rule leaves out.
func fillRuleDefaults(tags map[string]string) {
	tags[driver.GCPRuleProtocolTag] = cmp.Or(tags[driver.GCPRuleProtocolTag], protoTCP)
	tags[driver.GCPRuleNetworkTierTag] = cmp.Or(tags[driver.GCPRuleNetworkTierTag], tierPremium)
}

// ruleSubnet names the subnetwork of a rule the same way for every form of the
// reference.
func ruleSubnet(tags map[string]string) string {
	ref := tags[driver.GCPRuleSubnetworkTag]

	project := scope.FromPath(ref)
	if project == "" {
		project = tags[driver.GCPRuleProjectTag]
	}

	return project + "/" + tags[driver.GCPRuleScopeTag] + "/" + ref[strings.LastIndex(ref, "/")+1:]
}

// sameFrontend reports whether two internal rules would receive the same
// traffic: one IP of one subnetwork, one protocol and an overlapping port.
func sameFrontend(a, b map[string]string) bool {
	if a[driver.GCPRuleIPAddressTag] != b[driver.GCPRuleIPAddressTag] || ruleSubnet(a) != ruleSubnet(b) ||
		a[driver.GCPRuleProtocolTag] != b[driver.GCPRuleProtocolTag] {
		return false
	}

	for _, x := range rulePorts(a) {
		for _, y := range rulePorts(b) {
			if x.from <= y.to && y.from <= x.to {
				return true
			}
		}
	}

	return false
}

// activateRule ends the creation of a rule: it stores the IP the rule leased.
// Rules may share the IP of a SHARED_LOADBALANCER_VIP address only with
// distinct protocols or ports, and that check and the write are one step.
func (m *Mock) activateRule(arn, ip string) (active driver.LBInfo, err error) {
	m.frontendMu.Lock()
	defer m.frontendMu.Unlock()

	if pending, ok := m.lbs.Get(arn); ok && m.frontendTaken(withIP(pending.Tags, ip)) {
		return active, cerrors.Newf(cerrors.InvalidArgument, "IP address '%s' is already being used by another resource", ip)
	}

	if !m.lbs.Update(arn, func(cur driver.LBInfo) driver.LBInfo {
		cur.Tags, cur.State = withIP(cur.Tags, ip), lbStateActive
		active = cur

		return cur
	}) {
		return active, lbNotFound(arn)
	}

	return active, nil
}

// withIP returns a copy of a rule's tags with ip as its IP. An empty ip changes
// nothing.
func withIP(tags map[string]string, ip string) map[string]string {
	out := maps.Clone(tags)
	if ip != "" {
		out[driver.GCPRuleIPAddressTag] = ip
	}

	return out
}

// frontendTaken reports whether an active rule already receives the traffic an
// internal rule with tags asks for.
func (m *Mock) frontendTaken(tags map[string]string) bool {
	if subnet, _ := ruleLease(tags); subnet == "" {
		return false
	}

	return m.lbs.Any(func(_ string, other driver.LBInfo) bool {
		subnet, _ := ruleLease(other.Tags)

		return other.State == lbStateActive && subnet != "" && sameFrontend(tags, other.Tags)
	})
}
