package armtemplate

import (
	"math/big"
	"net/netip"
	"strconv"
)

const (
	ipv4Bits    = 32
	ipv6Bits    = 128
	ipv4Bytes   = 4
	ipv6Bytes   = 16
	ipv4PtPLen  = 31
	ipv4HostLen = 32
)

func addCIDR(t map[string]fn) {
	t["parsecidr"] = eager("parseCidr", 1, 1, fnParseCIDR)
	t["cidrsubnet"] = eager("cidrSubnet", triple, triple, fnCIDRSubnet)
	t["cidrhost"] = eager("cidrHost", pair, pair, fnCIDRHost)
}

func fnParseCIDR(_ *Context, a []any) (any, error) {
	p, err := netip.ParsePrefix(toStr(a[0]))
	if err != nil {
		return nil, fnError("parseCidr", "the value is not a valid CIDR range")
	}

	p = p.Masked()
	bits := prefixTotalBits(p.Addr())
	network := addrToBigInt(p.Addr())
	mask := prefixMask(bits, p.Bits())
	last := lastAddr(network, bits, p.Bits())

	out := map[string]any{
		"network": p.Addr().String(),
		"netmask": bigIntToAddr(mask, p.Addr().Is4()).String(),
		"cidr":    int64(p.Bits()),
	}

	if p.Addr().Is4() {
		out["broadcast"] = bigIntToAddr(last, true).String()

		firstUsable, lastUsable := ipv4UsableRange(network, last, p.Bits())
		out["firstUsable"] = bigIntToAddr(firstUsable, true).String()
		out["lastUsable"] = bigIntToAddr(lastUsable, true).String()

		return out, nil
	}

	out["firstUsable"] = p.Addr().String()
	out["lastUsable"] = bigIntToAddr(last, false).String()

	return out, nil
}

func ipv4UsableRange(network, broadcast *big.Int, prefixLen int) (first, last *big.Int) {
	if prefixLen >= ipv4PtPLen && prefixLen <= ipv4HostLen {
		return new(big.Int).Set(network), new(big.Int).Set(broadcast)
	}

	one := big.NewInt(1)

	return new(big.Int).Add(network, one), new(big.Int).Sub(broadcast, one)
}

func fnCIDRSubnet(_ *Context, a []any) (any, error) {
	p, err := netip.ParsePrefix(toStr(a[0]))
	if err != nil {
		return nil, fnError("cidrSubnet", "the value is not a valid CIDR range")
	}

	newPrefix, err := toInt("cidrSubnet", a[1])
	if err != nil {
		return nil, err
	}

	idx, err := toInt("cidrSubnet", a[pair])
	if err != nil {
		return nil, err
	}

	bits := prefixTotalBits(p.Addr())
	if int(newPrefix) < p.Bits() || int(newPrefix) > bits {
		return nil, fnError("cidrSubnet", "newCIDR must be between the base prefix length and address bit width")
	}

	shift := bits - int(newPrefix)
	maxSubnets := new(big.Int).Lsh(big.NewInt(1), uint(int(newPrefix)-p.Bits()))

	if idx < 0 || big.NewInt(idx).Cmp(maxSubnets) >= 0 {
		return nil, fnError("cidrSubnet", "subnetIndex is out of range")
	}

	p = p.Masked()
	offset := new(big.Int).Lsh(big.NewInt(idx), uint(shift))
	subAddr := new(big.Int).Add(addrToBigInt(p.Addr()), offset)

	return bigIntToAddr(subAddr, p.Addr().Is4()).String() + "/" + strconv.FormatInt(newPrefix, 10), nil
}

func fnCIDRHost(_ *Context, a []any) (any, error) {
	p, err := netip.ParsePrefix(toStr(a[0]))
	if err != nil {
		return nil, fnError("cidrHost", "the value is not a valid CIDR range")
	}

	idx, err := toInt("cidrHost", a[1])
	if err != nil {
		return nil, err
	}

	p = p.Masked()
	if p.Addr().Is4() && p.Bits() >= ipv4PtPLen {
		return nil, fnError("cidrHost", "IPv4 /31 and /32 ranges have no usable host addresses")
	}

	bits := prefixTotalBits(p.Addr())
	network := addrToBigInt(p.Addr())
	last := lastAddr(network, bits, p.Bits())

	firstUsable, lastUsable := network, last
	if p.Addr().Is4() {
		firstUsable, lastUsable = ipv4UsableRange(network, last, p.Bits())
	} else if p.Bits() < ipv6Bits {
		firstUsable = new(big.Int).Add(network, big.NewInt(1))
	}

	count := new(big.Int).Sub(lastUsable, firstUsable)
	count.Add(count, big.NewInt(1))

	if idx < 0 || big.NewInt(idx).Cmp(count) >= 0 {
		return nil, fnError("cidrHost", "hostIndex is out of range")
	}

	host := new(big.Int).Add(firstUsable, big.NewInt(idx))

	return bigIntToAddr(host, p.Addr().Is4()).String(), nil
}

func prefixTotalBits(addr netip.Addr) int {
	if addr.Is4() {
		return ipv4Bits
	}

	return ipv6Bits
}

func addrToBigInt(addr netip.Addr) *big.Int {
	return new(big.Int).SetBytes(addr.AsSlice())
}

func bigIntToAddr(n *big.Int, isV4 bool) netip.Addr {
	size := ipv6Bytes
	if isV4 {
		size = ipv4Bytes
	}

	buf := make([]byte, size)
	n.FillBytes(buf)
	addr, _ := netip.AddrFromSlice(buf)

	return addr
}

func prefixMask(totalBits, prefixLen int) *big.Int {
	ones := new(big.Int).Lsh(big.NewInt(1), uint(totalBits))
	ones.Sub(ones, big.NewInt(1))

	hostBits := totalBits - prefixLen
	hostMask := new(big.Int).Lsh(big.NewInt(1), uint(hostBits))
	hostMask.Sub(hostMask, big.NewInt(1))

	return ones.Xor(ones, hostMask)
}

func lastAddr(network *big.Int, totalBits, prefixLen int) *big.Int {
	hostBits := totalBits - prefixLen
	hostMask := new(big.Int).Lsh(big.NewInt(1), uint(hostBits))
	hostMask.Sub(hostMask, big.NewInt(1))

	return new(big.Int).Or(network, hostMask)
}
