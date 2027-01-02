package memorystore

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"maps"
	"math"
	"net/netip"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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

	privateServiceAccess = "PRIVATE_SERVICE_ACCESS"

	autoRange = "auto"

	fieldSecondaryIPRange = "secondaryIpRange"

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

	persistenceDisabled   = "DISABLED"
	persistenceRDB        = "RDB"
	defaultSnapshotEvery  = "TWENTY_FOUR_HOURS"
	minPersistenceVersion = redis50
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

	if err := checkRanges(spec, old); err != nil {
		return nil, err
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

	persistence, err := resolvePersistence(spec.Persistence, old, version, now)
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
		spec.CustomerManagedKey = old.CustomerManagedKey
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

	return nil
}

// checkRanges checks the form of the ranges a request sets.
func checkRanges(spec, old *driver.RedisSpec) error {
	if old == nil {
		if err := checkRange("reservedIpRange", spec.ReservedIPRange, spec.ConnectMode, reservedBits(spec)); err != nil {
			return err
		}
	} else if spec.SecondaryIPRange == old.SecondaryIPRange {
		return nil
	}

	if spec.SecondaryIPRange == autoRange {
		return nil
	}

	return checkRange(fieldSecondaryIPRange, spec.SecondaryIPRange, spec.ConnectMode, replicaPrefix)
}

// checkRange checks one range against the connect mode. With private service
// access it names an allocated range, never a CIDR. With direct peering it is an
// IPv4 CIDR: the secondary range exactly a /28, the reserved range large enough
// for the instance.
func checkRange(field, r, connectMode string, maxBits int) error {
	if r == "" {
		return nil
	}

	if connectMode == privateServiceAccess {
		if strings.Contains(r, "/") {
			return errors.Newf(errors.InvalidArgument,
				"%s %q must be the name of an allocated IP address range with %s", field, r, privateServiceAccess)
		}

		return nil
	}

	prefix, err := netip.ParsePrefix(r)
	valid := err == nil && prefix.Addr().Is4()

	switch {
	case field == fieldSecondaryIPRange:
		if !valid || prefix.Bits() != replicaPrefix {
			return errors.Newf(errors.InvalidArgument, "%s %q must be an IPv4 CIDR range of size /%d or \"auto\"", field, r, replicaPrefix)
		}
	case !valid || prefix.Bits() > maxBits:
		return errors.Newf(errors.InvalidArgument, "%s %q must be an IPv4 CIDR range of /%d or larger", field, r, maxBits)
	}

	return nil
}

// networkRef names the VPC network an instance is attached to.
type networkRef struct {
	project, name string
}

// instanceNetwork resolves the authorized network of an instance. A bare name
// is a network of the instance's own project.
func (m *Mock) instanceNetwork(key, scopeProject string, spec *driver.RedisSpec) networkRef {
	project := scopeProject
	if _, parent := splitName(key); parent != "" {
		project, _, _ = strings.Cut(strings.TrimPrefix(parent, "projects/"), "/locations/")
	}

	if project == "" {
		project = m.opts.ProjectID
	}

	if spec == nil || spec.AuthorizedNetwork == "" {
		return networkRef{project: project, name: defaultNetwork}
	}

	if _, rest, ok := strings.Cut(spec.AuthorizedNetwork, "projects/"); ok {
		if owner, name, ok := strings.Cut(rest, "/global/networks/"); ok {
			return networkRef{project: owner, name: name}
		}
	}

	return networkRef{project: project, name: path.Base(spec.AuthorizedNetwork)}
}

// networkReader is the slice of the VPC service that range checks use.
type networkReader interface {
	DescribeVPCs(ctx context.Context, ids []string) ([]netdriver.VPCInfo, error)
	DescribeSubnets(ctx context.Context, ids []string) ([]netdriver.SubnetInfo, error)
}

// SetNetworking wires the VPC service whose subnets an instance's ranges must
// not overlap. Without it only the ranges of other instances count.
func (m *Mock) SetNetworking(n networkReader) {
	m.networking = n
}

// subnetRanges lists the subnet ranges of a network. It calls the VPC service,
// so the caller must not hold mu.
func (m *Mock) subnetRanges(ctx context.Context, network networkRef) ([]netip.Prefix, error) {
	if m.networking == nil {
		return nil, nil
	}

	ctx = scope.WithProject(ctx, network.project)

	vpcs, err := m.networking.DescribeVPCs(ctx, nil)
	if err != nil {
		return nil, err
	}

	subnets, err := m.networking.DescribeSubnets(ctx, nil)
	if err != nil {
		return nil, err
	}

	var ranges []netip.Prefix

	for i := range vpcs {
		if vpcs[i].Tags[netdriver.GCPNetworkNameTag] != network.name {
			continue
		}

		for j := range subnets {
			if subnets[j].VPCID == vpcs[i].ID {
				ranges = append(ranges, subnetPrefixes(&subnets[j])...)
			}
		}
	}

	return ranges, nil
}

// subnetPrefixes lists the primary and the secondary ranges of a subnet.
func subnetPrefixes(subnet *netdriver.SubnetInfo) []netip.Prefix {
	var secondary []netdriver.GCPSecondaryRange

	// A subnet without secondary ranges has no tag to decode.
	_ = json.Unmarshal([]byte(subnet.Tags[netdriver.GCPSubnetSecondaryTag]), &secondary)

	cidrs := make([]string, 1, 1+len(secondary))
	cidrs[0] = subnet.CIDRBlock

	for i := range secondary {
		cidrs = append(cidrs, secondary[i].IPCIDRRange)
	}

	var ranges []netip.Prefix

	for _, cidr := range cidrs {
		if p, err := netip.ParsePrefix(cidr); err == nil {
			ranges = append(ranges, p)
		}
	}

	return ranges
}

// addressClaim is the address space an instance holds in its network.
type addressClaim struct {
	network networkRef
	ranges  []netip.Prefix
}

// usedAddresses is the address space taken in an instance's authorized network,
// which its ranges must stay clear of. Other networks have their own.
type usedAddresses struct {
	network networkRef
	ranges  []netip.Prefix
}

func (u *usedAddresses) add(ranges ...netip.Prefix) {
	u.ranges = append(u.ranges, ranges...)
}

// checkUnused refuses a requested CIDR range that overlaps a used one.
func (u *usedAddresses) checkUnused(field string, r netip.Prefix) error {
	if i := slices.IndexFunc(u.ranges, r.Overlaps); i >= 0 {
		return errors.Newf(errors.InvalidArgument, "%s %q overlaps %s, which is already in use in network %q",
			field, r, u.ranges[i], u.network.name)
	}

	return nil
}

// assignAddresses fills in the ranges of an instance being created and returns
// its host address, which lies inside its reserved range. The addresses stay
// claimed until the create ends. spec is nil for an engine other than Redis.
func (m *Mock) assignAddresses(ctx context.Context, name, project string, spec *driver.RedisSpec) (string, error) {
	if spec == nil {
		spec = &driver.RedisSpec{}
	}

	network := m.instanceNetwork(name, project, spec)

	subnets, err := m.subnetRanges(ctx, network)
	if err != nil {
		return "", err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	used := m.usedRanges(name, network)
	used.add(subnets...)

	block, err := assignReservedRange(name, spec, used)
	if err != nil {
		return "", err
	}

	used.add(block)

	if err := assignSecondaryRange(name, spec, used); err != nil {
		return "", err
	}

	host := hostIn(block)
	pending := m.creating[name]
	pending.addresses = addressClaim{network: network, ranges: instanceRanges(spec, host)}
	m.creating[name] = pending

	return host.String(), nil
}

// assignReservedRange returns the block an instance's host comes from: the
// requested CIDR range, or a free block when the request names none. A range
// that is not a CIDR is the name of an allocated one, whose addresses cloudemu
// does not know, so its host comes from a free block too.
func assignReservedRange(name string, spec *driver.RedisSpec, used *usedAddresses) (netip.Prefix, error) {
	if block, err := netip.ParsePrefix(spec.ReservedIPRange); err == nil {
		return block, used.checkUnused("reservedIpRange", block)
	}

	// A picked block also leaves the secondary range the request names alone.
	taken := used.ranges
	if secondary, err := netip.ParsePrefix(spec.SecondaryIPRange); err == nil {
		taken = append(slices.Clip(taken), secondary)
	}

	block, err := freeBlock(name, primaryOffset, reservedBits(spec), taken)
	if err == nil && spec.ReservedIPRange == "" {
		spec.ReservedIPRange = block.String()
	}

	return block, err
}

// changeSecondaryRange assigns the secondary range an update sets. The caller
// holds mu and passes the subnet ranges of the instance's network.
func (m *Mock) changeSecondaryRange(key string, info *driver.CacheInfo, spec *driver.RedisSpec, subnets []netip.Prefix) error {
	if info.Redis != nil && spec.SecondaryIPRange == info.Redis.SecondaryIPRange {
		return nil
	}

	used := m.usedRanges(key, m.instanceNetwork(key, info.Scope.Project, spec))
	used.add(subnets...)

	// The instance's own ranges, less the secondary one being replaced.
	own := *info
	own.Redis = cloneSpec(spec)
	own.Redis.SecondaryIPRange = ""
	used.add(cachedRanges(&own)...)

	return assignSecondaryRange(key, spec, used)
}

// reservedBits is the prefix length of the smallest range an instance fits in.
func reservedBits(spec *driver.RedisSpec) int {
	if spec.ReadReplicasMode == readReplicasEnabled {
		return replicaPrefix
	}

	return instancePrefix
}

// assignSecondaryRange checks a requested secondary CIDR range, or picks a /28
// for "auto".
func assignSecondaryRange(name string, spec *driver.RedisSpec, used *usedAddresses) error {
	if spec.SecondaryIPRange != autoRange {
		if r, err := netip.ParsePrefix(spec.SecondaryIPRange); err == nil {
			return used.checkUnused("secondaryIpRange", r)
		}

		return nil
	}

	block, err := freeBlock(name, secondaryOffset, replicaPrefix, used.ranges)
	if err != nil {
		return err
	}

	spec.SecondaryIPRange = block.String()

	return nil
}

// usedRanges collects the addresses every instance but the named one holds,
// creates in flight included. The caller holds mu.
func (m *Mock) usedRanges(except string, network networkRef) *usedAddresses {
	used := &usedAddresses{network: network}

	hold := func(key string, claim addressClaim) {
		if key != except && claim.network == network {
			used.add(claim.ranges...)
		}
	}

	for key := range m.creating {
		hold(key, m.creating[key].addresses)
	}

	for key, cd := range m.caches.All() {
		hold(key, addressClaim{
			network: m.instanceNetwork(key, cd.info.Scope.Project, cd.info.Redis),
			ranges:  cachedRanges(&cd.info),
		})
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

func resolvePersistence(
	req *driver.RedisPersistence, old *driver.RedisSpec, version string, now time.Time,
) (*driver.RedisPersistence, error) {
	if req == nil || req.Mode == "" || req.Mode == "PERSISTENCE_MODE_UNSPECIFIED" || req.Mode == persistenceDisabled {
		return &driver.RedisPersistence{Mode: persistenceDisabled}, nil
	}

	if req.Mode != persistenceRDB {
		return nil, errors.Newf(errors.InvalidArgument, "invalid persistenceMode %q", req.Mode)
	}

	// Like every other setting, only turning RDB on is checked.
	if !savesRDB(old) && !versionAtLeast(version, minPersistenceVersion) {
		return nil, errors.Newf(errors.InvalidArgument,
			"persistenceMode %s needs Redis 5.0 or later, the instance runs %s", persistenceRDB, version)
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

// savesRDB reports whether a stored instance has RDB persistence.
func savesRDB(spec *driver.RedisSpec) bool {
	return spec != nil && spec.Persistence != nil && spec.Persistence.Mode == persistenceRDB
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

	if savesRDB(old) {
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

// updatableFields are the fields instances.patch can change. The rest are
// immutable or changed through a custom method.
func updatableFields() []string {
	return []string{
		"displayName", "labels", "memorySizeGb", "redisConfigs", "replicaCount", "authEnabled", "maintenancePolicy",
		"readReplicasMode", "secondaryIpRange", "persistenceConfig", "maintenanceVersion",
	}
}

// CheckInstanceMask implements driver.RedisInstanceOps.
func (*Mock) CheckInstanceMask(_ context.Context, fields []string) error {
	if len(fields) == 0 {
		return errors.New(errors.InvalidArgument, "updateMask is required: name at least one field to update")
	}

	if slices.Contains(fields, "redisVersion") {
		return errors.New(errors.InvalidArgument, "redisVersion cannot be changed with patch; use the upgrade method")
	}

	for _, f := range fields {
		if sub, ok := strings.CutPrefix(f, "persistenceConfig."); ok && persistenceSubfield(sub) {
			continue
		}

		if !slices.Contains(updatableFields(), f) {
			return errors.New(errors.InvalidArgument, "field "+f+" in updateMask cannot be updated")
		}
	}

	return nil
}

func persistenceSubfield(name string) bool {
	switch name {
	case "persistenceMode", "rdbSnapshotPeriod", "rdbSnapshotStartTime":
		return true
	}

	return false
}
