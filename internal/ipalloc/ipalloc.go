// Package ipalloc hands out host addresses from an IPv4 subnet range the way
// GCP and Azure do, and aligned ranges from an address pool, so every holder
// draws from the same rules and never collides. Its functions are pure: the
// caller owns the set of used addresses and the lock that guards it.
package ipalloc

import (
	"encoding/binary"
	"net"
)

// Layout is a cloud's rule for the addresses it keeps back in every subnet.
type Layout int

const (
	// Azure reserves the network address, the next three and the broadcast
	// address, so the first host is .4.
	Azure Layout = iota
	// GCP reserves the network address, the gateway (.1), the second-to-last
	// address and the broadcast address, so the first host is .2.
	GCP
)

// reserved returns how many addresses the layout keeps at the low and high
// ends of a range.
func (l Layout) reserved() (low, high uint32) {
	const (
		azureLow, azureHigh = 4, 1
		gcpLow, gcpHigh     = 2, 2
	)

	if l == GCP {
		return gcpLow, gcpHigh
	}

	return azureLow, azureHigh
}

// FirstFree returns the lowest free IPv4 host address in cidr, skipping the
// layout's reserved addresses and any address in used. It returns "" for a
// non-IPv4 CIDR, a range too small to host one address, or an exhausted range.
func (l Layout) FirstFree(cidr string, used map[string]bool) string {
	first, last, ok := l.hostRange(cidr)
	if !ok {
		return ""
	}

	for v := first; v <= last; v++ {
		var buf [net.IPv4len]byte

		binary.BigEndian.PutUint32(buf[:], v)

		ip := net.IP(buf[:]).String()
		if !used[ip] {
			return ip
		}
	}

	return ""
}

// Usable reports whether ip is an assignable host address of cidr: inside the
// range and not one of the layout's reserved addresses.
func (l Layout) Usable(cidr, ip string) bool {
	first, last, ok := l.hostRange(cidr)
	if !ok {
		return false
	}

	v4 := net.ParseIP(ip).To4()
	if v4 == nil {
		return false
	}

	v := binary.BigEndian.Uint32(v4)

	return v >= first && v <= last
}

// hostRange returns the first and last assignable addresses of an IPv4 cidr.
func (l Layout) hostRange(cidr string) (first, last uint32, ok bool) {
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		return 0, 0, false
	}

	base := ipnet.IP.To4()
	if base == nil || len(ipnet.Mask) != net.IPv4len {
		return 0, 0, false
	}

	low, high := l.reserved()
	netInt := binary.BigEndian.Uint32(base)
	broadcast := netInt | ^binary.BigEndian.Uint32(ipnet.Mask)

	// The range must hold the reserved addresses plus at least one host.
	if broadcast-netInt+1 <= low+high {
		return 0, 0, false
	}

	return netInt + low, broadcast - high, true
}

// FreeBlock returns the network address of the first block of the given
// prefix length inside pool, aligned to its size, that overlaps no range in
// used. It returns "" for a non-IPv4 pool, a pool of the whole address space,
// a prefix outside the pool, or a pool with no free block.
func FreeBlock(pool string, prefix int, used []*net.IPNet) string {
	_, p, err := net.ParseCIDR(pool)
	if err != nil || p.IP.To4() == nil {
		return ""
	}

	const ipv4Bits = 32

	poolBits, _ := p.Mask.Size()
	if poolBits == 0 || prefix < poolBits || prefix > ipv4Bits {
		return ""
	}

	base := binary.BigEndian.Uint32(p.IP.To4())
	step := uint32(1) << (ipv4Bits - prefix)
	blocks := uint32(1) << (prefix - poolBits)

	for i := range blocks {
		var buf [net.IPv4len]byte

		binary.BigEndian.PutUint32(buf[:], base+i*step)

		cand := &net.IPNet{IP: net.IP(buf[:]), Mask: net.CIDRMask(prefix, ipv4Bits)}
		if !overlapsAny(cand, used) {
			return cand.IP.String()
		}
	}

	return ""
}

func overlapsAny(c *net.IPNet, set []*net.IPNet) bool {
	for _, t := range set {
		if c.Contains(t.IP) || t.Contains(c.IP) {
			return true
		}
	}

	return false
}
