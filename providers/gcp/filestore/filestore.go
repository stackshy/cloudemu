// Package filestore is the in-memory backend for the Google Cloud Filestore
// instance control plane (file.googleapis.com/v1). It owns every instance and
// the address counter, so they are saved with the GCP provider and survive a
// snapshot, a reset and restore, and a --persist restart. The NFS data plane
// is not modeled.
package filestore

import (
	"encoding/binary"
	"net"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
)

const (
	// ipHostOffset is the host index within a reservedIpRange CIDR assigned to a
	// network's ipAddresses (real Filestore reserves a small block and uses one
	// of its hosts).
	ipHostOffset uint32 = 2

	// privateIPBase is 10.0.0.0, the base for a synthesized ipAddress when no
	// reservedIpRange CIDR is given.
	privateIPBase uint32 = 0x0A000000

	ipCounterMask = 0xFFFF
)

var _ driver.Filestore = (*Mock)(nil)

// Mock is the Filestore backend, keyed by full instance resource name.
type Mock struct {
	mu        sync.RWMutex
	clock     config.Clock
	instances map[string]*driver.Instance
	nextIP    uint32
}

// New returns an empty Filestore backend on the provider's clock.
func New(opts *config.Options) *Mock {
	return &Mock{clock: opts.Clock, instances: make(map[string]*driver.Instance)}
}

// Owns reports whether the named instance exists.
//
//cloudemu:nointercept a routing lookup on a path shared with other services; no Filestore operation
func (m *Mock) Owns(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	_, ok := m.instances[name]

	return ok
}

// OwnsAnyIn reports whether any instance lives in parent.
//
//cloudemu:nointercept a routing lookup on a path shared with other services; no Filestore operation
func (m *Mock) OwnsAnyIn(parent string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for name := range m.instances {
		if strings.HasPrefix(name, parent+instancesPath) {
			return true
		}
	}

	return false
}

// assignIPs fills each network's output-only ipAddresses. Callers hold m.mu.
// A network whose reservedIpRange is a CIDR gets a host inside it; otherwise a
// deterministic private address is synthesized so the field is always populated
// (as real Filestore assigns one on create).
func (m *Mock) assignIPs(inst *driver.Instance) {
	for i := range inst.Networks {
		n := &inst.Networks[i]
		if len(n.IPAddresses) > 0 {
			continue
		}

		if ip, ok := hostInCIDR(n.ReservedIPRange, ipHostOffset); ok {
			n.IPAddresses = []string{ip}
			continue
		}

		m.nextIP++
		n.IPAddresses = []string{ipFromUint32(privateIPBase + (m.nextIP & ipCounterMask))}
	}
}

// hostInCIDR returns the offset-th host address of cidr (e.g. offset 2 of
// 10.0.0.0/29 is 10.0.0.2). ok is false when cidr is not a valid IPv4 CIDR.
func hostInCIDR(cidr string, offset uint32) (string, bool) {
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", false
	}

	ip4 := ipnet.IP.To4()
	if ip4 == nil {
		return "", false
	}

	return ipFromUint32(binary.BigEndian.Uint32(ip4) + offset), true
}

// ipFromUint32 renders a big-endian uint32 as a dotted IPv4 string.
func ipFromUint32(v uint32) string {
	out := make(net.IP, net.IPv4len)
	binary.BigEndian.PutUint32(out, v)

	return out.String()
}
