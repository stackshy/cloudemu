package clouddns

import (
	"net"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

// checkPrivateConfig checks the settings only a private zone has. It has one
// of forwarding and peering, not both.
// https://cloud.google.com/dns/docs/reference/rest/v1/managedZones
func checkPrivateConfig(private bool, fwd *driver.ForwardingConfig, peer *driver.PeeringConfig) error {
	switch {
	case (fwd != nil || peer != nil) && !private:
		return cerrors.New(cerrors.InvalidArgument, "forwardingConfig and peeringConfig are only supported on private zones")
	case fwd != nil && peer != nil:
		return cerrors.New(cerrors.InvalidArgument, "forwardingConfig and peeringConfig cannot both be set on a zone")
	case fwd != nil:
		return checkForwarding(fwd)
	case peer != nil && peer.TargetNetworkURL == "":
		return cerrors.New(cerrors.InvalidArgument, "peeringConfig.targetNetwork.networkUrl is required")
	}

	return nil
}

func checkForwarding(fwd *driver.ForwardingConfig) error {
	if len(fwd.TargetNameServers) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "forwardingConfig requires at least one targetNameServers entry")
	}

	for _, t := range fwd.TargetNameServers {
		ip := net.ParseIP(t.IPv4Address)
		if ip == nil || ip.To4() == nil || strings.Contains(t.IPv4Address, ":") {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid forwarding target ipv4Address %q", t.IPv4Address)
		}

		if !validForwardingPath(t.ForwardingPath) {
			return cerrors.New(cerrors.InvalidArgument, "forwardingPath must be one of default, private")
		}
	}

	return nil
}

// validForwardingPath reports whether p is a forwardingPath, or left out.
func validForwardingPath(p string) bool {
	switch p {
	case "", "default", "private":
		return true
	default:
		return false
	}
}

// checkChangeShape applies the rules of a change that do not depend on the
// record sets of the zone: none named twice, the apex NS and SOA kept, and
// complete additions within the zone. A zone that does not exist is left to
// the caller's next check.
// https://cloud.google.com/dns/docs/reference/rest/v1/changes
func (m *Mock) checkChangeShape(zoneID string, deletions []driver.RecordInfo, additions []driver.RecordConfig) error {
	zone, ok := m.zones.Get(zoneID)
	if !ok {
		return nil
	}

	deleting := make(map[string]bool, len(deletions))
	for i := range deletions {
		if err := nameOnce(deleting, "deletions", deletions[i].Name, deletions[i].Type); err != nil {
			return err
		}
	}

	adding := make(map[string]bool, len(additions))
	for i := range additions {
		if err := nameOnce(adding, "additions", additions[i].Name, additions[i].Type); err != nil {
			return err
		}
	}

	for i := range deletions {
		d := &deletions[i]
		if isApexRecordSet(&zone, d.Name, d.Type) && !adding[d.Name+"|"+d.Type] {
			return cerrors.Newf(cerrors.InvalidArgument, "the resource record set at the zone apex (%s) cannot be deleted", d.Type)
		}
	}

	return checkAdditionShapes(zoneDNSName(&zone), additions)
}

func nameOnce(seen map[string]bool, list, name, rtype string) error {
	key := name + "|" + rtype
	if seen[key] {
		return cerrors.Newf(cerrors.InvalidArgument, "the change's %s list the resource record set %s (%s) more than once", list, name, rtype)
	}

	seen[key] = true

	return nil
}

func checkAdditionShapes(dnsName string, additions []driver.RecordConfig) error {
	for i := range additions {
		a := &additions[i]
		if a.Name == "" || a.Type == "" || a.TTL < 0 || (len(a.Values) == 0 && a.RoutingPolicy == nil) {
			return cerrors.New(cerrors.InvalidArgument, "an addition must have a name, type, a non-negative ttl, and at least one rrdata")
		}

		// The match is on whole labels: evilexample.com. is not in example.com.
		if a.Name != dnsName && !strings.HasSuffix(a.Name, "."+dnsName) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"the resource record set name %s is not within the managed zone's DNS name %s", a.Name, dnsName)
		}
	}

	return nil
}
