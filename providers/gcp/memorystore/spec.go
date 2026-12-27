package memorystore

import (
	"hash/fnv"
	"maps"
	"math"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	minMemoryGB            = 1
	maxMemoryGB            = 300
	minReadReplicaMemoryGB = 5
	maxReadReplicas        = 5
	defaultReadReplicas    = 2
	minReadReplicaVersion  = redis50

	readReplicasEnabled  = "READ_REPLICAS_ENABLED"
	readReplicasDisabled = "READ_REPLICAS_DISABLED"

	autoRange = "auto"

	// instancePrefix is the smallest range an instance fits in, replicaPrefix the
	// smallest with read replicas and for a secondary range.
	instancePrefix = 29
	replicaPrefix  = 28

	// Blocks cloudemu picks are 10.x.y.0 for the primary and 10.x.y.16 for the
	// secondary range; the instance answers on the third address of its range.
	privateFirstOctet = 10
	primaryOffset     = 0
	secondaryOffset   = 16
	hostOffset        = 3

	persistenceDisabled  = "DISABLED"
	persistenceRDB       = "RDB"
	defaultSnapshotEvery = "TWENTY_FOUR_HOURS"
)

// resolveSpec checks a requested spec against the instance's tier and version
// and fills the defaults. old is the stored spec, nil on create. On update only
// the fields that change are checked, as the real API does.
func resolveSpec(req, old *driver.RedisSpec, tier, version string, now time.Time) (*driver.RedisSpec, error) {
	if req == nil && old != nil {
		return cloneSpec(old), nil
	}

	spec := requestedSpec(req, old)

	c := specChanges(spec, old)

	if c.memory {
		if err := checkMemory(spec.MemorySizeGB); err != nil {
			return nil, err
		}
	}

	if err := checkReadReplicas(spec, old, c, tier, version); err != nil {
		return nil, err
	}

	if c.replicas || c.mode {
		if err := resolveReplicaCount(spec, old == nil, tier); err != nil {
			return nil, err
		}
	}

	if err := checkRedisConfigs(spec, old, version); err != nil {
		return nil, err
	}

	persistence, err := resolvePersistence(spec.Persistence, old, now)
	spec.Persistence = persistence

	return spec, err
}

func checkMemory(gb int) error {
	if gb < minMemoryGB || gb > maxMemoryGB {
		return errors.Newf(errors.InvalidArgument, "memorySizeGb must be between %d and %d, got %d", minMemoryGB, maxMemoryGB, gb)
	}

	return nil
}

// requestedSpec copies a request, defaulting an absent one to the smallest
// instance and the read replicas mode to disabled. An update keeps the settings
// that are fixed at create.
func requestedSpec(req, old *driver.RedisSpec) *driver.RedisSpec {
	spec := &driver.RedisSpec{MemorySizeGB: minMemoryGB}
	if req != nil {
		spec = cloneSpec(req)
	}

	if old != nil {
		spec.ReservedIPRange = old.ReservedIPRange
		spec.AuthorizedNetwork = old.AuthorizedNetwork
		spec.ConnectMode = old.ConnectMode
		spec.TransitEncryptionMode = old.TransitEncryptionMode
	}

	// "auto" asks for the range the instance already has, if any.
	if old != nil && spec.SecondaryIPRange == autoRange && old.SecondaryIPRange != "" {
		spec.SecondaryIPRange = old.SecondaryIPRange
	}

	if spec.ReadReplicasMode == "" {
		spec.ReadReplicasMode = readReplicasDisabled
	}

	return spec
}

// changes records which parts of a spec differ from the stored one. Every part
// counts as changed on create.
type changes struct {
	memory, mode, replicas bool
}

func specChanges(spec, old *driver.RedisSpec) changes {
	if old == nil {
		return changes{memory: true, mode: true, replicas: true}
	}

	return changes{
		memory:   spec.MemorySizeGB != old.MemorySizeGB,
		mode:     spec.ReadReplicasMode != old.ReadReplicasMode,
		replicas: spec.ReplicaCount != old.ReplicaCount,
	}
}

func checkReadReplicas(spec, old *driver.RedisSpec, c changes, tier, version string) error {
	enabling := c.mode && spec.ReadReplicasMode == readReplicasEnabled

	if c.mode && spec.ReadReplicasMode != readReplicasDisabled && !enabling {
		return errors.Newf(errors.InvalidArgument, "invalid readReplicasMode %q", spec.ReadReplicasMode)
	}

	if err := checkReplicaMode(spec, old, c, enabling); err != nil {
		return err
	}

	if spec.ReadReplicasMode != readReplicasEnabled || (!enabling && !c.memory) {
		return nil
	}

	return checkReplicaRequirements(spec, tier, version)
}

// checkReplicaRequirements checks what an instance with read replicas needs.
func checkReplicaRequirements(spec *driver.RedisSpec, tier, version string) error {
	switch {
	case tier != tierStandardHA:
		return errors.New(errors.InvalidArgument, "read replicas are only supported on STANDARD_HA instances")
	case !versionAtLeast(version, minReadReplicaVersion):
		return errors.Newf(errors.InvalidArgument, "read replicas need Redis 5.0 or later, the instance runs %s", version)
	case spec.MemorySizeGB < minReadReplicaMemoryGB:
		return errors.Newf(errors.InvalidArgument,
			"read replicas need memorySizeGb of at least %d, got %d", minReadReplicaMemoryGB, spec.MemorySizeGB)
	}

	return nil
}

// checkReplicaMode checks a change of readReplicasMode and secondaryIpRange.
func checkReplicaMode(spec, old *driver.RedisSpec, c changes, enabling bool) error {
	if old == nil {
		return nil
	}

	switch {
	case c.mode && old.ReadReplicasMode == readReplicasEnabled:
		return errors.New(errors.InvalidArgument, "read replicas cannot be disabled once they are enabled")
	case spec.SecondaryIPRange != old.SecondaryIPRange && !enabling:
		return errors.New(errors.InvalidArgument, "secondaryIpRange can only be set when read replicas are enabled")
	case enabling && spec.SecondaryIPRange == "":
		return errors.New(errors.InvalidArgument,
			"secondaryIpRange is required when enabling read replicas on an existing instance")
	}

	return checkSecondaryRange(spec.SecondaryIPRange)
}

// checkSecondaryRange takes "auto", an allocated range name, or a CIDR of /28
// or larger.
func checkSecondaryRange(r string) error {
	if !strings.Contains(r, "/") {
		return nil
	}

	prefix, err := netip.ParsePrefix(r)
	if err != nil || prefix.Bits() > replicaPrefix {
		return errors.Newf(errors.InvalidArgument, "secondaryIpRange %q must be a /28 or larger CIDR range", r)
	}

	return nil
}

// assignAddresses fills in the ranges of an instance being created and returns
// its host address, which lies inside its reserved range. The addresses stay
// claimed until the create ends. spec is nil for an engine other than Redis.
func (m *Mock) assignAddresses(name string, spec *driver.RedisSpec) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	used := m.usedRanges(name)

	if spec == nil {
		spec = &driver.RedisSpec{}
	}

	// A range that is not a CIDR is the name of an allocated one, whose addresses
	// cloudemu does not know: the host then comes from a free block.
	block, err := netip.ParsePrefix(spec.ReservedIPRange)
	if err != nil {
		if block, err = freeBlock(name, primaryOffset, reservedBits(spec), used); err != nil {
			return "", err
		}
	}

	if spec.ReservedIPRange == "" {
		spec.ReservedIPRange = block.String()
	}

	if err := assignSecondaryRange(name, spec, append(used, block)); err != nil {
		return "", err
	}

	host := hostIn(block)
	m.creating[name] = instanceRanges(spec, host)

	return host.String(), nil
}

// reservedBits is the prefix length of the smallest range an instance fits in.
func reservedBits(spec *driver.RedisSpec) int {
	if spec.ReadReplicasMode == readReplicasEnabled {
		return replicaPrefix
	}

	return instancePrefix
}

// assignSecondaryRange picks a /28 for an "auto" secondaryIpRange.
func assignSecondaryRange(name string, spec *driver.RedisSpec, used []netip.Prefix) error {
	if spec == nil || spec.SecondaryIPRange != autoRange {
		return nil
	}

	block, err := freeBlock(name, secondaryOffset, replicaPrefix, used)
	if err != nil {
		return err
	}

	spec.SecondaryIPRange = block.String()

	return nil
}

// usedRanges lists the addresses every instance but the named one holds,
// creates in flight included. The caller holds mu.
func (m *Mock) usedRanges(except string) []netip.Prefix {
	var used []netip.Prefix

	for key, claimed := range m.creating {
		if key != except {
			used = append(used, claimed...)
		}
	}

	for key, cd := range m.caches.All() {
		if key != except {
			used = append(used, cachedRanges(&cd.info)...)
		}
	}

	return used
}

// cachedRanges is instanceRanges for a stored cache.
func cachedRanges(info *driver.CacheInfo) []netip.Prefix {
	var host netip.Addr
	if endpoint, err := netip.ParseAddrPort(info.Endpoint); err == nil {
		host = endpoint.Addr()
	}

	spec := info.Redis
	if spec == nil {
		spec = &driver.RedisSpec{}
	}

	return instanceRanges(spec, host)
}

// instanceRanges lists the addresses an instance holds: its CIDR ranges and the
// block around its host, which matters when no CIDR range is recorded for it.
func instanceRanges(spec *driver.RedisSpec, host netip.Addr) []netip.Prefix {
	var ranges []netip.Prefix

	for _, r := range []string{spec.ReservedIPRange, spec.SecondaryIPRange} {
		if p, err := netip.ParsePrefix(r); err == nil {
			ranges = append(ranges, p)
		}
	}

	if p, err := host.Prefix(instancePrefix); err == nil && p.IsValid() {
		ranges = append(ranges, p)
	}

	return ranges
}

// freeBlock picks a block of 10.0.0.0/8 that overlaps no used range. The search
// starts at a place derived from the instance name, so a name keeps its address.
func freeBlock(name string, offset byte, bits int, used []netip.Prefix) (netip.Prefix, error) {
	const thirdOctetBits = 8

	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	start := h.Sum32()

	for i := range uint32(math.MaxUint16 + 1) {
		n := uint16(start + i) //nolint:gosec // wraps around the 65536 blocks on purpose

		//nolint:gosec // takes the high and the low byte of n
		addr := netip.AddrFrom4([4]byte{privateFirstOctet, byte(n >> thirdOctetBits), byte(n), offset})

		if block := netip.PrefixFrom(addr, bits); !overlapsAny(block, used) {
			return block, nil
		}
	}

	return netip.Prefix{}, errors.New(errors.ResourceExhausted, "no unused IP range is left for the instance")
}

func overlapsAny(p netip.Prefix, used []netip.Prefix) bool {
	return slices.ContainsFunc(used, p.Overlaps)
}

// hostIn is the address an instance gets inside its range.
func hostIn(block netip.Prefix) netip.Addr {
	host := block.Masked().Addr()
	for range hostOffset {
		host = host.Next()
	}

	return host
}

// replicaRange is the default and valid replicaCount range for an instance.
func replicaRange(tier, mode string) (want, lo, hi int) {
	switch {
	case tier == tierStandardHA && mode == readReplicasEnabled:
		return defaultReadReplicas, 1, maxReadReplicas
	case tier == tierStandardHA:
		return 1, 1, 1
	default:
		return 0, 0, 0
	}
}

// resolveReplicaCount applies the per-tier replicaCount rules. On create a zero
// count takes the default: 0 for BASIC, 1 for STANDARD_HA, 2 with read replicas.
func resolveReplicaCount(spec *driver.RedisSpec, create bool, tier string) error {
	want, lo, hi := replicaRange(tier, spec.ReadReplicasMode)

	if create && spec.ReplicaCount == 0 {
		spec.ReplicaCount = want
	}

	if spec.ReplicaCount < lo || spec.ReplicaCount > hi {
		return errors.Newf(errors.InvalidArgument,
			"replicaCount %d is out of range [%d-%d] for this instance", spec.ReplicaCount, lo, hi)
	}

	return nil
}

func resolvePersistence(req *driver.RedisPersistence, old *driver.RedisSpec, now time.Time) (*driver.RedisPersistence, error) {
	if req == nil || req.Mode == "" || req.Mode == "PERSISTENCE_MODE_UNSPECIFIED" || req.Mode == persistenceDisabled {
		return &driver.RedisPersistence{Mode: persistenceDisabled}, nil
	}

	if req.Mode != persistenceRDB {
		return nil, errors.Newf(errors.InvalidArgument, "invalid persistenceMode %q", req.Mode)
	}

	out := *req

	switch out.SnapshotPeriod {
	case "", "SNAPSHOT_PERIOD_UNSPECIFIED":
		out.SnapshotPeriod = defaultSnapshotEvery
	case "ONE_HOUR", "SIX_HOURS", "TWELVE_HOURS", defaultSnapshotEvery:
	default:
		return nil, errors.Newf(errors.InvalidArgument, "invalid rdbSnapshotPeriod %q", out.SnapshotPeriod)
	}

	start, err := snapshotStart(out.SnapshotStartTime, old, now)
	out.SnapshotStartTime = start

	return &out, err
}

// snapshotStart checks a requested RDB start time. Without one the stored time
// carries over, or the snapshots start now.
func snapshotStart(req string, old *driver.RedisSpec, now time.Time) (string, error) {
	if req != "" {
		if _, err := time.Parse(time.RFC3339, req); err != nil {
			return "", errors.New(errors.InvalidArgument, "rdbSnapshotStartTime must be an RFC 3339 timestamp")
		}

		return req, nil
	}

	if old != nil && old.Persistence != nil && old.Persistence.Mode == persistenceRDB {
		return old.Persistence.SnapshotStartTime, nil
	}

	return now.UTC().Format(time.RFC3339), nil
}

func cloneSpec(s *driver.RedisSpec) *driver.RedisSpec {
	if s == nil {
		return nil
	}

	out := *s
	out.RedisConfigs = maps.Clone(s.RedisConfigs)

	if s.Persistence != nil {
		p := *s.Persistence
		out.Persistence = &p
	}

	return &out
}

func versionAtLeast(version, floor string) bool {
	return slices.Index(redisVersions, version) >= slices.Index(redisVersions, floor)
}
