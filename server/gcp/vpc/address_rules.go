package vpc

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	purposeVPCPeering = "VPC_PEERING"

	minPeeringPrefix = 8
	maxPeeringPrefix = 29
)

// validEnum reports whether v is one of the allowed values.
func validEnum(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}

	return false
}

func addressEnumOK(field, v string) bool {
	switch field {
	case fieldAddressType:
		return validEnum(v, addressTypeInternal, addressTypeExternal)
	case fieldNetworkTier:
		return validEnum(v, "PREMIUM", "STANDARD")
	case fieldIPVersion:
		return validEnum(v, "IPV4", "IPV6")
	}

	return validEnum(v, "GCE_ENDPOINT", "DNS_RESOLVER", purposeVPCPeering, "NAT_AUTO", "IPSEC_INTERCONNECT",
		"SHARED_LOADBALANCER_VIP", "PRIVATE_SERVICE_CONNECT",
		"PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP0", "PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP1")
}

const (
	fieldAddressType = "addressType"
	fieldNetworkTier = "networkTier"
	fieldIPVersion   = "ipVersion"
	fieldPurpose     = "purpose"
)

// checkAddressBody validates the name and the enum fields of an address insert.
func checkAddressBody(w http.ResponseWriter, name string, body map[string]any) bool {
	if !checkResourceName(w, name) {
		return false
	}

	for _, field := range []string{fieldAddressType, fieldNetworkTier, fieldIPVersion, fieldPurpose} {
		if val, ok := body[field].(string); ok && val != "" && !addressEnumOK(field, val) {
			writeInvalidField(w, "resource."+field, val, "Not a valid value for this field.")
			return false
		}
	}

	if p, ok := body["prefixLength"].(float64); ok && (p < 0 || p > 128) {
		writeInvalidField(w, "resource.prefixLength", strconv.Itoa(int(p)), "Must be between 0 and 128.")
		return false
	}

	return checkPeeringFields(w, body)
}

// checkPeeringFields requires a VPC_PEERING address to name its network and a
// prefixLength the allocator can serve.
func checkPeeringFields(w http.ResponseWriter, body map[string]any) bool {
	if body[fieldPurpose] != purposeVPCPeering {
		return true
	}

	if n, _ := body["network"].(string); n == "" {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonRequired,
			"Required field 'resource.network' not specified"))
		return false
	}

	if p, ok := body["prefixLength"].(float64); !ok || p < minPeeringPrefix || p > maxPeeringPrefix {
		writeInvalidField(w, "resource.prefixLength", "", "A VPC_PEERING range needs a prefixLength between 8 and 29.")
		return false
	}

	return true
}
