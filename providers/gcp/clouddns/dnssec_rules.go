package clouddns

import (
	"cmp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

func validateDNSSEC(c *driver.DNSSECConfig) error {
	if c == nil {
		return nil
	}

	switch c.State {
	case "", driver.GCPDNSSECOff, dnssecOn, dnssecTransfer:
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for 'entity.managedZone.dnssecConfig.state': '%s'", c.State)
	}

	switch c.NonExistence {
	case "", "nsec", driver.GCPDNSSECNonExistence3:
		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for 'entity.managedZone.dnssecConfig.nonExistence': '%s'", c.NonExistence)
	}
}

func signed(c *driver.DNSSECConfig) bool {
	return c != nil && (c.State == dnssecOn || c.State == dnssecTransfer)
}

func nonExistenceOf(c *driver.DNSSECConfig) string {
	if c.NonExistence == "" {
		return driver.GCPDNSSECNonExistence3
	}

	return c.NonExistence
}

// mergeDNSSEC overlays the sub-fields an update provides onto the current
// config. A nil update keeps the current one and an entirely empty one clears it.
func mergeDNSSEC(cur, in *driver.DNSSECConfig) *driver.DNSSECConfig {
	if in == nil {
		return cur
	}

	if in.State == "" && in.NonExistence == "" && in.DefaultKeySpecs == nil {
		return nil
	}

	out := cloneDNSSEC(cur)
	if out == nil {
		out = &driver.DNSSECConfig{}
	}

	if in.State != "" {
		out.State = in.State
	}

	if in.NonExistence != "" {
		out.NonExistence = in.NonExistence
	}

	if in.DefaultKeySpecs != nil {
		out.DefaultKeySpecs = cloneDNSSEC(in).DefaultKeySpecs
	}

	return out
}

// replaceDNSSEC is the config managedZones.update stores: a field in leaves out
// gets the default of Cloud DNS.
func replaceDNSSEC(in *driver.DNSSECConfig) *driver.DNSSECConfig {
	out := cloneDNSSEC(in)
	out.State = cmp.Or(out.State, driver.GCPDNSSECOff)
	out.NonExistence = cmp.Or(out.NonExistence, driver.GCPDNSSECNonExistence3)

	return out
}

// checkDNSSECUpdate validates the merged config and enforces that nonExistence
// and defaultKeySpecs only change while DNSSEC is off.
func checkDNSSECUpdate(cur, next *driver.DNSSECConfig) error {
	if err := validateDNSSEC(next); err != nil {
		return err
	}

	if !signed(cur) || !signed(next) {
		return nil
	}

	if nonExistenceOf(next) != nonExistenceOf(cur) {
		return cerrors.New(cerrors.InvalidArgument, "dnssecConfig.nonExistence can only be changed while the DNSSEC state is off.")
	}

	for _, t := range []string{keyTypeKSK, keyTypeZSK} {
		if keySpecFor(cur, t) != keySpecFor(next, t) {
			return cerrors.New(cerrors.InvalidArgument, "dnssecConfig.defaultKeySpecs can only be changed while the DNSSEC state is off.")
		}
	}

	return nil
}
