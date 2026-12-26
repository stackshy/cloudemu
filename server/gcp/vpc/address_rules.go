package vpc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	purposeVPCPeering = "VPC_PEERING"

	ipv4Bits        = 32
	peeringPoolBase = "10.0.0.0"
	peeringPoolBits = 8
)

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
