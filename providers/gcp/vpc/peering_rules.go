package vpc

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// CheckGCPPeeringInsert checks the fields of a new network peering. Its name
// must comply with RFC1035.
func (*Mock) CheckGCPPeeringInsert(_ context.Context, spec *driver.GCPPeeringSpec) error {
	if err := checkPeeringFields(spec); err != nil {
		return err
	}

	if !validRFC1035(spec.Name) {
		return invalidField(spec.NameField, spec.Name, "Must be a match of regex '"+nameRegex+"'")
	}

	return nil
}

// CheckGCPPeeringChange checks a request that updates or removes the peering it
// names.
func (*Mock) CheckGCPPeeringChange(_ context.Context, spec *driver.GCPPeeringSpec) error {
	return checkPeeringFields(spec)
}

// checkPeeringFields requires a name, and rejects a stackType or updateStrategy
// that the compute API does not define.
func checkPeeringFields(spec *driver.GCPPeeringSpec) error {
	if spec.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "peering name required")
	}

	switch spec.StackType {
	case "", stackIPv4Only, stackDual:
	default:
		return invalidField("networkPeering.stackType", spec.StackType, "Must be IPV4_ONLY or IPV4_IPV6.")
	}

	switch spec.UpdateStrategy {
	case "", "UNSPECIFIED", "INDEPENDENT", "CONSENSUS":
	default:
		return invalidField("networkPeering.updateStrategy", spec.UpdateStrategy, "Must be INDEPENDENT or CONSENSUS.")
	}

	return nil
}
