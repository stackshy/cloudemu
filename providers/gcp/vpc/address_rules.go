package vpc

import "github.com/stackshy/cloudemu/v2/services/networking/driver"

const (
	networkTierStandard = "STANDARD"

	purposePassthroughGroup0 = "PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP0"
	purposePassthroughGroup1 = "PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP1"
)

// checkNewAddress checks the name and fields of a new address, for an insert and
// for what fills it in.
func checkNewAddress(addr *driver.GCPAddress, obj map[string]any) error {
	if err := checkNewName(addr.Name); err != nil {
		return err
	}

	if err := checkAddressFields(obj); err != nil {
		return err
	}

	return checkAddressScope(addr.Scope == driver.GCPScopeGlobal, obj)
}

// checkAddressScope rejects a networkTier or purpose the address cannot have
// in its scope. Only a regional external address has a choice of tier: global
// and internal addresses are always PREMIUM.
func checkAddressScope(global bool, body map[string]any) error {
	if str(body, fieldNetworkTier) == networkTierStandard {
		if global {
			return invalidField("resource.networkTier", networkTierStandard, "Global addresses must use PREMIUM.")
		}

		if str(body, fieldAddressType) == addressTypeInternal {
			return invalidField("resource.networkTier", networkTierStandard, "Internal addresses must use PREMIUM.")
		}
	}

	purpose := str(body, fieldPurpose)

	switch {
	case purpose == "" || global == globalPurpose(purpose):
		return nil
	case global:
		return invalidField("resource.purpose", purpose, "This purpose is only valid for regional addresses.")
	default:
		return invalidField("resource.purpose", purpose, "This purpose is only valid for global addresses.")
	}
}

// globalPurpose reports whether a purpose belongs to global addresses. Every
// other purpose belongs to regional ones.
func globalPurpose(purpose string) bool {
	switch purpose {
	case purposeVPCPeering, purposePSC, purposePassthroughGroup0, purposePassthroughGroup1:
		return true
	}

	return false
}
