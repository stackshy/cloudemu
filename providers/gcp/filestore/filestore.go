// Package filestore is the in-memory backend for the Google Cloud Filestore
// instance control plane (file.googleapis.com/v1). It owns every instance and
// the address counter, so they are saved with the GCP provider and survive a
// snapshot, a reset and restore, and a --persist restart. The NFS data plane
// is not modeled.
package filestore

import (
	"encoding/binary"
	"maps"
	"net"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Defaults real Filestore fills in for a field the request omits.
const (
	StateReady = "READY"

	DefaultConnectMode = "DIRECT_PEERING"
	DefaultAccessMode  = "READ_WRITE"
	DefaultSquashMode  = "NO_ROOT_SQUASH"
	DefaultAddressMode = "MODE_IPV4"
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

// Instance is the stored, normalized state of one Filestore instance.
type Instance struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Tier        string            `json:"tier"`
	State       string            `json:"state"`
	CreateTime  time.Time         `json:"createTime"`
	Labels      map[string]string `json:"labels,omitempty"`
	FileShares  []FileShare       `json:"fileShares,omitempty"`
	Networks    []Network         `json:"networks,omitempty"`
	Etag        string            `json:"etag,omitempty"`
	KMSKeyName  string            `json:"kmsKeyName,omitempty"`
}

// FileShare is one file share of an instance.
type FileShare struct {
	Name             string      `json:"name"`
	CapacityGb       int64       `json:"capacityGb"`
	SourceBackup     string      `json:"sourceBackup,omitempty"`
	NFSExportOptions []NFSExport `json:"nfsExportOptions,omitempty"`
}

// NFSExport is one NFS export option of a file share.
type NFSExport struct {
	IPRanges   []string `json:"ipRanges,omitempty"`
	Network    string   `json:"network,omitempty"`
	AccessMode string   `json:"accessMode"`
	SquashMode string   `json:"squashMode"`
	AnonUID    int64    `json:"anonUid,omitempty"`
	AnonGID    int64    `json:"anonGid,omitempty"`
}

// Network is one network an instance is attached to.
type Network struct {
	Network         string   `json:"network"`
	Modes           []string `json:"modes,omitempty"`
	ReservedIPRange string   `json:"reservedIpRange,omitempty"`
	IPAddresses     []string `json:"ipAddresses,omitempty"`
	ConnectMode     string   `json:"connectMode,omitempty"`
}

// InstancePatch holds the masked fields of an update; a false Set bit leaves
// the field untouched.
type InstancePatch struct {
	Description    string
	Labels         map[string]string
	FileShares     []FileShare
	SetDescription bool
	SetLabels      bool
	SetFileShares  bool
}

// clone returns a deep copy, so a caller can read the instance after the lock
// is released without racing a concurrent patch.
func (m *Instance) clone() *Instance {
	cp := *m
	cp.Labels = maps.Clone(m.Labels)
	cp.FileShares = cloneShares(m.FileShares)

	if m.Networks != nil {
		cp.Networks = make([]Network, len(m.Networks))

		for i, n := range m.Networks {
			n.Modes = slices.Clone(n.Modes)
			n.IPAddresses = slices.Clone(n.IPAddresses)
			cp.Networks[i] = n
		}
	}

	return &cp
}

func cloneShares(in []FileShare) []FileShare {
	if in == nil {
		return nil
	}

	out := make([]FileShare, len(in))

	for i, fs := range in {
		if fs.NFSExportOptions != nil {
			opts := make([]NFSExport, len(fs.NFSExportOptions))

			for j, opt := range fs.NFSExportOptions {
				opt.IPRanges = slices.Clone(opt.IPRanges)
				opts[j] = opt
			}

			fs.NFSExportOptions = opts
		}

		out[i] = fs
	}

	return out
}

// Mock is the Filestore backend, keyed by full instance resource name.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	mu        sync.RWMutex
	clock     config.Clock
	instances map[string]*Instance
	nextIP    uint32
}

// New returns an empty Filestore backend on the provider's clock.
func New(opts *config.Options) *Mock {
	return &Mock{clock: opts.Clock, instances: make(map[string]*Instance)}
}

// Now is the provider's clock, so operation records share its time.
func (s *Mock) Now() time.Time { return s.clock.Now() }

// Owns reports whether the named instance exists. The handler uses it to
// claim only Filestore item traffic on the path it shares with Memorystore.
func (s *Mock) Owns(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	_, ok := s.instances[name]

	return ok
}

// OwnsAnyIn reports whether any instance lives in (project, location).
func (s *Mock) OwnsAnyIn(project, location string) bool {
	prefix := LocationPrefix(project, location)

	s.mu.RLock()
	defer s.mu.RUnlock()

	for name := range s.instances {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}

	return false
}

// Create stores m under name, READY, with createTime and ipAddresses filled
// in, and returns a copy.
func (s *Mock) Create(name string, m *Instance) (*Instance, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.instances[name]; ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "instance %s already exists", name)
	}

	stored := m.clone()
	stored.Name = name
	stored.State = StateReady
	stored.CreateTime = s.clock.Now()
	s.assignIPs(stored)
	s.instances[name] = stored

	return stored.clone(), nil
}

// Get returns a copy of the named instance.
func (s *Mock) Get(name string) (*Instance, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	m, ok := s.instances[name]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %s not found", name)
	}

	return m.clone(), nil
}

// List returns copies of every instance in (project, location), by name.
func (s *Mock) List(project, location string) []*Instance {
	prefix := LocationPrefix(project, location)

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*Instance, 0)

	for name, m := range s.instances {
		if strings.HasPrefix(name, prefix) {
			out = append(out, m.clone())
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// Patch applies the masked fields of upd to the named instance.
func (s *Mock) Patch(name string, upd *InstancePatch) (*Instance, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	m, ok := s.instances[name]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %s not found", name)
	}

	next := m.clone()

	if upd.SetDescription {
		next.Description = upd.Description
	}

	if upd.SetLabels {
		next.Labels = maps.Clone(upd.Labels)
	}

	if upd.SetFileShares {
		next.FileShares = cloneShares(upd.FileShares)
	}

	s.instances[name] = next

	return next.clone(), nil
}

// Delete removes the named instance.
func (s *Mock) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.instances[name]; !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %s not found", name)
	}

	delete(s.instances, name)

	return nil
}

// LocationPrefix is the resource-name prefix shared by every instance in a
// (project, location).
func LocationPrefix(project, location string) string {
	return "projects/" + project + "/locations/" + location + "/instances/"
}

// assignIPs fills each network's output-only ipAddresses. Callers hold s.mu.
// A network whose reservedIpRange is a CIDR gets a host inside it; otherwise a
// deterministic private address is synthesized so the field is always populated
// (as real Filestore assigns one on create).
func (s *Mock) assignIPs(m *Instance) {
	for i := range m.Networks {
		n := &m.Networks[i]
		if len(n.IPAddresses) > 0 {
			continue
		}

		if ip, ok := hostInCIDR(n.ReservedIPRange, ipHostOffset); ok {
			n.IPAddresses = []string{ip}
			continue
		}

		s.nextIP++
		n.IPAddresses = []string{ipFromUint32(privateIPBase + (s.nextIP & ipCounterMask))}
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
