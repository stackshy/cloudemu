package vpcaccess

import (
	"encoding/json"
	"net"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

const (
	maxConnectorIDLen = 25
	connectorPrefix   = 28
	ipv4Bits          = 32
)

// validConnectorID reports whether id matches ^[a-z][-a-z0-9]{0,23}[a-z0-9]$:
// 2 to 25 characters, a lowercase letter first, a letter or digit last.
func validConnectorID(id string) bool {
	if len(id) < 2 || len(id) > maxConnectorIDLen || id[len(id)-1] == '-' {
		return false
	}

	for i := 0; i < len(id); i++ {
		if !labelChar(id[i], i == 0) {
			return false
		}
	}

	return true
}

// labelChar reports whether c may appear at its position of the id: a
// lowercase letter anywhere, a digit or dash after the first character.
func labelChar(c byte, first bool) bool {
	if c >= 'a' && c <= 'z' {
		return true
	}

	return !first && (c == '-' || (c >= '0' && c <= '9'))
}

// stringField reads a top-level string member of a connector body.
func stringField(fields map[string]json.RawMessage, key string) string {
	var s string

	if raw, ok := fields[key]; ok {
		_ = json.Unmarshal(raw, &s)
	}

	return s
}

// lastSegment returns the final path segment of a network reference.
func lastSegment(ref string) string {
	for i := len(ref) - 1; i >= 0; i-- {
		if ref[i] == '/' {
			return ref[i+1:]
		}
	}

	return ref
}

// checkConnectorRange enforces the connector range rules: a network-based
// connector needs a network and an ipCidrRange that is a valid /28, and that
// range may not overlap another connector's range on the same network in the
// project. A connector that names a subnet takes its range from the subnet and
// is not checked. The caller holds the lock.
func (m *Mock) checkConnectorRange(cfg *vpcdriver.Config) error {
	if _, hasSubnet := cfg.Fields["subnet"]; hasSubnet {
		return nil
	}

	network := lastSegment(stringField(cfg.Fields, "network"))
	cidr := stringField(cfg.Fields, "ipCidrRange")

	if network == "" || cidr == "" {
		return cerrors.New(cerrors.InvalidArgument,
			"a connector needs either a subnet, or a network and an ipCidrRange")
	}

	mine, err := parseConnectorRange(cidr)
	if err != nil {
		return err
	}

	if id := m.overlappingConnector(cfg.Project, network, mine); id != "" {
		return cerrors.Newf(cerrors.InvalidArgument, "ipCidrRange %q overlaps the range of connector %q", cidr, id)
	}

	return nil
}

// overlappingConnector returns the id of a connector of the project on the same
// network whose range overlaps mine, or "".
func (m *Mock) overlappingConnector(project, network string, mine *net.IPNet) string {
	for _, r := range m.connectors.All() {
		if r.Project != project || lastSegment(stringField(r.Fields, "network")) != network {
			continue
		}

		if _, other, err := net.ParseCIDR(stringField(r.Fields, "ipCidrRange")); err == nil &&
			(other.Contains(mine.IP) || mine.Contains(other.IP)) {
			return r.ID
		}
	}

	return ""
}

// parseConnectorRange parses a connector's ipCidrRange, which must be an
// aligned /28.
func parseConnectorRange(cidr string) (*net.IPNet, error) {
	ip, n, err := net.ParseCIDR(cidr)
	if err != nil || !ip.Equal(n.IP) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "ipCidrRange %q is not a valid CIDR range", cidr)
	}

	if ones, bits := n.Mask.Size(); ones != connectorPrefix || bits != ipv4Bits {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "ipCidrRange %q must be a /28 range", cidr)
	}

	return n, nil
}
