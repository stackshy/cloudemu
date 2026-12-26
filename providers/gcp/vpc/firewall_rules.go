package vpc

import (
	"context"
	"net"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	maxFirewallPriority     = 65535
	defaultFirewallPriority = 1000
	defaultFirewallNetwork  = "global/networks/default"
)

// CheckGCPFirewallInsert checks the name and fields of a new firewall rule.
func (*Mock) CheckGCPFirewallInsert(_ context.Context, spec *driver.GCPFirewallSpec) error {
	if err := checkName(spec.Name); err != nil {
		return err
	}

	if err := checkFirewallFields(spec); err != nil {
		return err
	}

	return checkFirewallActions(spec)
}

// CheckGCPFirewallChange checks the fields a patch or update sends for the
// firewall rule cur. The network and direction are immutable after insert.
func (m *Mock) CheckGCPFirewallChange(ctx context.Context, project string, cur, spec *driver.GCPFirewallSpec) error {
	if err := checkFirewallFields(spec); err != nil {
		return err
	}

	if spec.Network != "" && !sameNetwork(spec.Network, cur.Network, project) {
		return invalidField("resource.network", spec.Network, "The network of a firewall rule cannot be changed.")
	}

	if spec.Direction != "" && spec.Direction != m.GCPFirewallDefaults(ctx, cur).Direction {
		return invalidField("resource.direction", spec.Direction, "The direction of a firewall rule cannot be changed.")
	}

	return nil
}

// CheckGCPFirewallActions checks the allowed and denied lists of a changed
// firewall rule.
func (*Mock) CheckGCPFirewallActions(_ context.Context, spec *driver.GCPFirewallSpec) error {
	return checkFirewallActions(spec)
}

// GCPFirewallDefaults returns spec with the defaults GCP fills in for an omitted
// network, direction and priority. Priority 0 is a valid value (the highest
// precedence), so only a nil one gets the default.
func (*Mock) GCPFirewallDefaults(_ context.Context, spec *driver.GCPFirewallSpec) *driver.GCPFirewallSpec {
	out := *spec

	if out.Network == "" {
		out.Network = defaultFirewallNetwork
	}

	if out.Direction == "" {
		out.Direction = directionIn
	}

	if out.Priority == nil {
		p := defaultFirewallPriority
		out.Priority = &p
	}

	return &out
}

// checkFirewallFields validates the fields of a firewall body that need no
// lookup: direction, priority, the source and destination ranges and the ports.
func checkFirewallFields(spec *driver.GCPFirewallSpec) error {
	switch spec.Direction {
	case "", directionIn, directionOut:
	default:
		return invalidField("resource.direction", spec.Direction, "Must be INGRESS or EGRESS.")
	}

	if spec.Priority != nil && (*spec.Priority < 0 || *spec.Priority > maxFirewallPriority) {
		return invalidField("resource.priority", strconv.Itoa(*spec.Priority), "Must be between 0 and 65535.")
	}

	if err := checkFirewallRanges("resource.sourceRanges", spec.SourceRanges); err != nil {
		return err
	}

	if err := checkFirewallRanges("resource.destinationRanges", spec.DestinationRanges); err != nil {
		return err
	}

	if err := checkFirewallPorts("resource.allowed", spec.Allowed); err != nil {
		return err
	}

	return checkFirewallPorts("resource.denied", spec.Denied)
}

// checkFirewallActions requires exactly one of allowed and denied.
func checkFirewallActions(spec *driver.GCPFirewallSpec) error {
	if (len(spec.Allowed) == 0) == (len(spec.Denied) == 0) {
		return invalidField("resource.allowed", "", "Exactly one of allowed or denied must be specified.")
	}

	return nil
}

// checkFirewallPorts requires every port of an allowed or denied list to be a
// port number or a range of them.
func checkFirewallPorts(field string, rules []driver.GCPFirewallRule) error {
	for i := range rules {
		for j, port := range rules[i].Ports {
			if !validPortRange(port) {
				return invalidField(field+"["+strconv.Itoa(i)+"].ports["+strconv.Itoa(j)+"]", port,
					"Must be a port number between 0 and 65535 or a range of them.")
			}
		}
	}

	return nil
}

// checkFirewallRanges requires every entry of a firewall range list to be an
// IPv4 or IPv6 CIDR range.
func checkFirewallRanges(field string, ranges []string) error {
	for i, s := range ranges {
		if _, _, err := net.ParseCIDR(s); err != nil {
			return invalidField(field+"["+strconv.Itoa(i)+"]", s, "Must be a CIDR range.")
		}
	}

	return nil
}

// sameNetwork reports whether two network references of a resource in project
// name the same network.
func sameNetwork(a, b, project string) bool {
	return refName(a) == refName(b) && refProject(a, project) == refProject(b, project)
}

// refName returns the last segment of a reference, the name of the resource.
func refName(ref string) string {
	return ref[strings.LastIndex(ref, "/")+1:]
}

// refProject returns the project a reference names, or fallback when it names
// none.
func refProject(ref, fallback string) string {
	if p := projectctx.FromPath(ref); p != "" {
		return p
	}

	return fallback
}
