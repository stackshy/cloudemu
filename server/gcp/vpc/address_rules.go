package vpc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	purposeVPCPeering        = "VPC_PEERING"
	purposePSC               = "PRIVATE_SERVICE_CONNECT"
	purposePassthroughGroup0 = "PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP0"
	purposePassthroughGroup1 = "PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP1"

	networkTierStandard = "STANDARD"

	minPeeringPrefix = 8
	maxPeeringPrefix = 29
	ipv4Bits         = 32
	ipv6Bits         = 128
	peeringPoolBase  = "10.0.0.0"
	peeringPoolBits  = 8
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
		return validEnum(v, defaultNetworkTier, networkTierStandard)
	case fieldIPVersion:
		return validEnum(v, "IPV4", "IPV6")
	}

	return validEnum(v, "GCE_ENDPOINT", "DNS_RESOLVER", purposeVPCPeering, "NAT_AUTO", "IPSEC_INTERCONNECT",
		"SHARED_LOADBALANCER_VIP", purposePSC, purposePassthroughGroup0, purposePassthroughGroup1)
}

const (
	fieldAddressType = "addressType"
	fieldNetworkTier = "networkTier"
	fieldIPVersion   = "ipVersion"
	fieldPurpose     = "purpose"
)

// checkAddressBody validates the name, IP address and enum fields of an
// address insert.
func checkAddressBody(w http.ResponseWriter, scope, name string, body map[string]any) bool {
	if !checkResourceName(w, name) || !checkAddressIP(w, body) || !checkAddressEnums(w, body) {
		return false
	}

	if p, ok := body["prefixLength"].(float64); ok && (p < 0 || p > 128) {
		writeInvalidField(w, "resource.prefixLength", strconv.Itoa(int(p)), "Must be between 0 and 128.")
		return false
	}

	return checkAddressScope(w, scope, body) && checkPeeringFields(w, body)
}

func checkAddressEnums(w http.ResponseWriter, body map[string]any) bool {
	for _, field := range []string{fieldAddressType, fieldNetworkTier, fieldIPVersion, fieldPurpose} {
		if val, ok := body[field].(string); ok && val != "" && !addressEnumOK(field, val) {
			writeInvalidField(w, "resource."+field, val, "Not a valid value for this field.")
			return false
		}
	}

	return true
}

func checkAddressIP(w http.ResponseWriter, body map[string]any) bool {
	if ip, _ := body["address"].(string); ip != "" && net.ParseIP(ip) == nil {
		writeInvalidField(w, "resource.address", ip, "Must be a valid IPv4 or IPv6 address.")
		return false
	}

	return true
}

// checkAddressScope rejects a networkTier or purpose the address cannot have
// in its scope. Only a regional external address has a choice of tier: global
// and internal addresses are always PREMIUM.
func checkAddressScope(w http.ResponseWriter, scope string, body map[string]any) bool {
	if body[fieldNetworkTier] == networkTierStandard {
		if scope == gcprest.ScopeGlobal {
			writeInvalidField(w, "resource."+fieldNetworkTier, networkTierStandard, "Global addresses must use PREMIUM.")
			return false
		}

		if body[fieldAddressType] == addressTypeInternal {
			writeInvalidField(w, "resource."+fieldNetworkTier, networkTierStandard, "Internal addresses must use PREMIUM.")
			return false
		}
	}

	purpose, _ := body[fieldPurpose].(string)
	if purpose == "" || (scope == gcprest.ScopeGlobal) == globalPurpose(purpose) {
		return true
	}

	detail := "This purpose is only valid for regional addresses."
	if globalPurpose(purpose) {
		detail = "This purpose is only valid for global addresses."
	}

	writeInvalidField(w, "resource."+fieldPurpose, purpose, detail)

	return false
}

// globalPurpose reports whether a purpose belongs to global addresses. Every
// other purpose belongs to regional ones.
func globalPurpose(purpose string) bool {
	return validEnum(purpose, purposeVPCPeering, purposePSC, purposePassthroughGroup0, purposePassthroughGroup1)
}

// checkPeeringFields requires a VPC_PEERING address to name its network and a
// prefixLength the allocator can serve.
func checkPeeringFields(w http.ResponseWriter, body map[string]any) bool {
	if body[fieldPurpose] != purposeVPCPeering {
		return true
	}

	if n, _ := body["network"].(string); n == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "required", "Required field 'resource.network' not specified")
		return false
	}

	if p, ok := body["prefixLength"].(float64); !ok || p < minPeeringPrefix || p > maxPeeringPrefix {
		writeInvalidField(w, "resource.prefixLength", "", "A VPC_PEERING range needs a prefixLength between 8 and 29.")
		return false
	}

	return true
}

// assignPeeringRange gives a VPC_PEERING address the aligned range of its
// prefixLength.
func (h *Handler) assignPeeringRange(ctx context.Context, project string, body map[string]any) error {
	prefix, _ := body["prefixLength"].(float64)

	addr := h.alignedPeeringRange(ctx, project, int(prefix))
	if addr == "" {
		return cerrors.New(cerrors.ResourceExhausted, "no free range of the requested size is available")
	}

	body["address"] = addr

	return nil
}

// alignedPeeringRange picks the first free block of the given prefix length in
// 10.0.0.0/8, aligned to its size and clear of every subnetwork range and
// every other VPC_PEERING range of the project. It returns the network
// address, or "" when the pool is exhausted.
func (h *Handler) alignedPeeringRange(ctx context.Context, project string, prefix int) string {
	var taken []*net.IPNet

	subnets, _ := h.net.DescribeSubnets(ctx, nil)
	for i := range subnets {
		if n, ok := parseCIDR(subnets[i].CIDRBlock); ok {
			taken = append(taken, n)
		}
	}

	for _, raw := range h.addresses.list(ctx, project, gcprest.ScopeGlobal) {
		var a struct {
			Address      string `json:"address"`
			PrefixLength int    `json:"prefixLength"`
			Purpose      string `json:"purpose"`
		}

		if json.Unmarshal(raw, &a) == nil && a.Purpose == purposeVPCPeering && a.PrefixLength > 0 {
			if _, n, err := net.ParseCIDR(a.Address + "/" + strconv.Itoa(a.PrefixLength)); err == nil {
				taken = append(taken, n)
			}
		}
	}

	base := binary.BigEndian.Uint32(net.ParseIP(peeringPoolBase).To4())
	size := uint32(1) << (ipv4Bits - prefix)
	end := base + uint32(1)<<(ipv4Bits-peeringPoolBits)

	for ip := base; ip < end; ip += size {
		var b [4]byte

		binary.BigEndian.PutUint32(b[:], ip)

		cand := &net.IPNet{IP: net.IP(b[:]), Mask: net.CIDRMask(prefix, ipv4Bits)}
		if !overlapsAny(cand, taken) {
			return cand.IP.String()
		}
	}

	return ""
}

func overlapsAny(c *net.IPNet, set []*net.IPNet) bool {
	for _, t := range set {
		if cidrsOverlap(c, t) {
			return true
		}
	}

	return false
}
