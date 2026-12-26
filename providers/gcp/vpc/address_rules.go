package vpc

import (
	"context"
	"net"
	"strconv"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	fieldAddress      = "address"
	fieldAddressType  = "addressType"
	fieldNetworkTier  = "networkTier"
	fieldIPVersion    = "ipVersion"
	fieldPurpose      = "purpose"
	fieldPrefixLength = "prefixLength"

	addressTypeInternal = "INTERNAL"
	addressTypeExternal = "EXTERNAL"
	networkTierPremium  = "PREMIUM"
	networkTierStandard = "STANDARD"

	purposeVPCPeering        = "VPC_PEERING"
	purposePassthroughGroup0 = "PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP0"
	purposePassthroughGroup1 = "PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP1"

	minPeeringPrefix = 8
	maxPeeringPrefix = 29
)

// CheckGCPAddressInsert validates the name, IP address, enum fields and prefix
// length of a new address, and that they fit its scope and purpose.
func (*Mock) CheckGCPAddressInsert(_ context.Context, addr driver.GCPAddress) error {
	if err := checkName(addr.Name); err != nil {
		return err
	}

	body, err := decodeObject(addr.Body)
	if err != nil {
		return err
	}

	if ip := str(body, fieldAddress); ip != "" && net.ParseIP(ip) == nil {
		return invalidField("resource.address", ip, "Must be a valid IPv4 or IPv6 address.")
	}

	if err := checkAddressEnums(body); err != nil {
		return err
	}

	if p, ok := num(body, fieldPrefixLength); ok && (p < 0 || p > ipv6Bits) {
		return invalidField("resource.prefixLength", strconv.Itoa(int(p)), "Must be between 0 and 128.")
	}

	if err := checkAddressScope(addr.Scope == driver.GCPScopeGlobal, body); err != nil {
		return err
	}

	return checkPeeringAddress(body)
}

func checkAddressEnums(body map[string]any) error {
	for _, f := range []struct {
		field   string
		allowed []string
	}{
		{fieldAddressType, []string{addressTypeInternal, addressTypeExternal}},
		{fieldNetworkTier, []string{networkTierPremium, networkTierStandard}},
		{fieldIPVersion, []string{"IPV4", "IPV6"}},
		{fieldPurpose, []string{
			"GCE_ENDPOINT", "DNS_RESOLVER", purposeVPCPeering, "NAT_AUTO", "IPSEC_INTERCONNECT",
			"SHARED_LOADBALANCER_VIP", purposePSC, purposePassthroughGroup0, purposePassthroughGroup1,
		}},
	} {
		if err := checkEnum(body, f.field, f.allowed...); err != nil {
			return err
		}
	}

	return nil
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

// checkPeeringAddress requires a VPC_PEERING address to name its network and a
// prefixLength the allocator can serve.
func checkPeeringAddress(body map[string]any) error {
	if str(body, fieldPurpose) != purposeVPCPeering {
		return nil
	}

	if str(body, fieldNetwork) == "" {
		return &driver.GCPRequiredFieldError{Field: "resource.network"}
	}

	if p, ok := num(body, fieldPrefixLength); !ok || p < minPeeringPrefix || p > maxPeeringPrefix {
		return invalidField("resource.prefixLength", "", "A VPC_PEERING range needs a prefixLength between 8 and 29.")
	}

	return nil
}
