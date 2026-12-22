package elasticache

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

var _ cachedriver.ServerlessCaches = (*Mock)(nil)

const (
	engineMemcachedName = engineMemcached

	serverlessReaderPort     = 6380
	maxServerlessRetain      = 35
	minStorageGB             = 1
	maxStorageGB             = 5000
	minECPU                  = 1000
	maxECPU                  = 15000000
	snapshotTypeManual       = "manual"
	connectionTypeVPC        = "vpc"
	networkTypeIPv4          = "ipv4"
	encryptionSSEElasti      = "sse-elasticache"
	encryptionSSEKMS         = "sse-kms"
	statusModifyingServer    = statusModifying
	hashModulus              = 36 * 36 * 36 * 36 * 36 * 36
	hashBase                 = 36
	maxServerlessDescription = 255
)

func serverlessNotFound(name string) *Fault {
	return newFault(cerrors.NotFound, FaultServerlessCacheNotFound, "serverless cache %q not found", name)
}

func serverlessInvalidState(name, status string) *Fault {
	return newFault(cerrors.FailedPrecondition, FaultInvalidServerlessCacheState,
		"serverless cache %q is not available (status %s)", name, status)
}

func serverlessSnapshotNotFound(name string) *Fault {
	return newFault(cerrors.NotFound, FaultServerlessSnapshotNotFound, "serverless cache snapshot %q not found", name)
}

func serverlessSnapshotExists(name string) *Fault {
	return newFault(cerrors.AlreadyExists, FaultServerlessSnapshotAlreadyExists,
		"serverless cache snapshot %q already exists", name)
}

// regionShort abbreviates a region the way serverless endpoints spell it
// (us-east-1 -> use1, ap-southeast-2 -> apse2).
func regionShort(region string) string {
	parts := strings.Split(region, "-")
	if len(parts) != 3 { //nolint:mnd // geo-direction-number
		return strings.ReplaceAll(region, "-", "")
	}

	dir := parts[1]
	short := ""

	for _, compass := range []string{"north", "south", "east", "west", "central"} {
		if rest, ok := strings.CutPrefix(dir, compass); ok {
			short += compass[:1]
			dir = rest
		}
	}

	return parts[0] + short + parts[2]
}

func endpointHash(name string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))

	return fmt.Sprintf("%06s", strconv.FormatUint(uint64(h.Sum32())%hashModulus, hashBase))
}

func serverlessVersions(engine, major string) (majorOut, full string) {
	switch engine {
	case engineValkey:
		if major == "" {
			major = "8"
		}

		return major, major + ".0"
	case engineMemcached:
		if major == "" {
			major = "1.6"
		}

		return major, major + ".21"
	default:
		if major == "" {
			major = "7"
		}

		return major, major + ".1"
	}
}

func validateUsageLimits(l *cachedriver.CacheUsageLimits) error {
	if l == nil {
		return nil
	}

	if err := checkLimit("DataStorage", l.DataStorage, minStorageGB, maxStorageGB); err != nil {
		return err
	}

	return checkLimit("ECPUPerSecond", l.ECPU, minECPU, maxECPU)
}

// checkLimit validates one Minimum/Maximum pair against its allowed range.
func checkLimit(name string, lim *cachedriver.UsageLimit, lower, upper int) error {
	if lim == nil {
		return nil
	}

	for _, v := range []int{lim.Minimum, lim.Maximum} {
		if v != 0 && (v < lower || v > upper) {
			return invalidValue("%s limits must be between %d and %d", name, lower, upper)
		}
	}

	if lim.Minimum != 0 && lim.Maximum != 0 && lim.Minimum > lim.Maximum {
		return invalidCombination("%s Minimum must not exceed Maximum", name)
	}

	return nil
}

func validateServerlessCreate(cfg *cachedriver.ServerlessCacheConfig) (string, error) {
	engine := strings.ToLower(cfg.Engine)
	if engine != engineRedis && engine != engineValkey && engine != engineMemcachedName {
		return "", invalidValue("Invalid value for Engine: %s", cfg.Engine)
	}

	if err := validateRBACID("ServerlessCacheName", cfg.Name); err != nil {
		return "", err
	}

	if len(cfg.Description) > maxServerlessDescription {
		return "", invalidValue("Description must be at most %d characters", maxServerlessDescription)
	}

	if err := validateServerlessNetwork(cfg.ConnectionType, cfg.NetworkType); err != nil {
		return "", err
	}

	if err := validateServerlessSnapshotSettings(cfg.SnapshotRetention, &cfg.DailySnapshotTime); err != nil {
		return "", err
	}

	return engine, validateUsageLimits(cfg.UsageLimits)
}

func validateServerlessNetwork(connectionType, networkType string) error {
	if connectionType != "" && connectionType != connectionTypeVPC && connectionType != "public" {
		return invalidValue("Invalid value for ConnectionType: %s", connectionType)
	}

	if networkType != "" && !slices.Contains([]string{networkTypeIPv4, "ipv6", "dual_stack"}, networkType) {
		return invalidValue("Invalid value for NetworkType: %s", networkType)
	}

	return nil
}

func validateServerlessSnapshotSettings(retention *int, daily *string) error {
	if retention != nil && (*retention < 0 || *retention > maxServerlessRetain) {
		return invalidValue("SnapshotRetentionLimit must be between 0 and %d", maxServerlessRetain)
	}

	if daily != nil && *daily != "" {
		if _, err := time.Parse("15:04", *daily); err != nil {
			return invalidValue("DailySnapshotTime must be HH:MM")
		}
	}

	return nil
}

// CreateServerlessCache creates a serverless cache.
func (m *Mock) CreateServerlessCache(ctx context.Context, cfg *cachedriver.ServerlessCacheConfig) (*cachedriver.ServerlessCache, error) {
	engine, err := validateServerlessCreate(cfg)
	if err != nil {
		return nil, err
	}

	if sgerr := m.checkSecurityGroups(ctx, cfg.SecurityGroupIDs); sgerr != nil {
		return nil, sgerr
	}

	name := strings.ToLower(cfg.Name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.serverless.Has(name) {
		return nil, newFault(cerrors.AlreadyExists, FaultServerlessCacheAlreadyExists,
			"serverless cache %q already exists", name)
	}

	if cfg.UserGroupID != "" {
		if engine == engineMemcachedName {
			return nil, invalidCombination("user groups apply only to Redis OSS and Valkey")
		}

		if gerr := m.requireGroupsOfEngine([]string{strings.ToLower(cfg.UserGroupID)}, engine); gerr != nil {
			return nil, gerr
		}
	}

	region := regionctx.RegionOr(ctx, m.opts.Region)
	sc := m.buildServerless(cfg, name, engine, region)

	m.serverless.Set(name, sc)
	m.seedTags(sc.ARN, cfg.Tags)
	m.serverlessSettle.Begin(name, statusCreating, m.opts.Clock.Now(), m.opts.SettleDuration(settle.DefaultCacheSettle))
	m.recordEvent(sourceServerlessCache, name, "Serverless cache created")

	return m.serverlessView(&sc), nil
}

func (m *Mock) buildServerless(cfg *cachedriver.ServerlessCacheConfig, name, engine, region string) cachedriver.ServerlessCache {
	major, full := serverlessVersions(engine, cfg.MajorEngineVersion)
	host := fmt.Sprintf("%s-%s.serverless.%s.cache.amazonaws.com", name, endpointHash(name), regionShort(region))

	sc := cachedriver.ServerlessCache{
		Name: name, ARN: "arn:aws:elasticache:" + region + ":" + m.opts.AccountID + ":serverlesscache:" + name,
		Description: cfg.Description, Status: statusAvailable, CreatedAt: m.opts.Clock.Now().UTC(),
		Engine: engine, MajorEngineVersion: major, FullEngineVersion: full,
		ConnectionType: orDefault(cfg.ConnectionType, connectionTypeVPC), NetworkType: orDefault(cfg.NetworkType, networkTypeIPv4),
		StorageEncryptionType: encryptionSSEElasti, KmsKeyID: cfg.KmsKeyID,
		UsageLimits: cfg.UsageLimits, EndpointAddress: host, EndpointPort: resolvePort(engine, 0),
		SubnetIDs: slices.Clone(cfg.SubnetIDs), SecurityGroupIDs: slices.Clone(cfg.SecurityGroupIDs),
		DailySnapshotTime: cfg.DailySnapshotTime, UserGroupID: strings.ToLower(cfg.UserGroupID),
	}

	if cfg.KmsKeyID != "" {
		sc.StorageEncryptionType = encryptionSSEKMS
	}

	if cfg.SnapshotRetention != nil {
		sc.SnapshotRetention = *cfg.SnapshotRetention
	}

	if engine != engineMemcachedName {
		sc.ReaderAddress, sc.ReaderPort = host, serverlessReaderPort
	}

	return sc
}

// serverlessView overlays the settle window on the stored status. The caller
// holds mu.
func (m *Mock) serverlessView(sc *cachedriver.ServerlessCache) *cachedriver.ServerlessCache {
	out := *sc
	out.Status = m.serverlessSettle.State(sc.Name, m.opts.Clock.Now(), sc.Status)
	out.SubnetIDs = slices.Clone(sc.SubnetIDs)
	out.SecurityGroupIDs = slices.Clone(sc.SecurityGroupIDs)

	return &out
}

// DescribeServerlessCaches lists serverless caches, or one by name.
func (m *Mock) DescribeServerlessCaches(_ context.Context, name string) ([]cachedriver.ServerlessCache, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if name != "" {
		sc, ok := m.serverless.Get(strings.ToLower(name))
		if !ok {
			return nil, serverlessNotFound(name)
		}

		return []cachedriver.ServerlessCache{*m.serverlessView(&sc)}, nil
	}

	all := m.serverless.SortedValues()
	out := make([]cachedriver.ServerlessCache, 0, len(all))

	for i := range all {
		out = append(out, *m.serverlessView(&all[i]))
	}

	return out, nil
}

// availableServerless returns the stored cache, requiring status available.
// The caller holds mu.
func (m *Mock) availableServerless(name string) (cachedriver.ServerlessCache, error) {
	sc, ok := m.serverless.Get(strings.ToLower(name))
	if !ok {
		return sc, serverlessNotFound(name)
	}

	if st := m.serverlessSettle.State(sc.Name, m.opts.Clock.Now(), sc.Status); st != statusAvailable {
		return sc, serverlessInvalidState(sc.Name, st)
	}

	return sc, nil
}

// ModifyServerlessCache changes a serverless cache's mutable settings.
func (m *Mock) ModifyServerlessCache(ctx context.Context, ch *cachedriver.ServerlessCacheChange) (*cachedriver.ServerlessCache, error) {
	if ch.RemoveUserGroup && ch.UserGroupID != "" {
		return nil, invalidCombination("RemoveUserGroup cannot be combined with UserGroupId")
	}

	if err := validateServerlessSnapshotSettings(ch.SnapshotRetention, ch.DailySnapshotTime); err != nil {
		return nil, err
	}

	if err := validateUsageLimits(ch.UsageLimits); err != nil {
		return nil, err
	}

	if err := m.checkSecurityGroups(ctx, ch.SecurityGroupIDs); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	sc, err := m.availableServerless(ch.Name)
	if err != nil {
		return nil, err
	}

	if cerr := m.applyServerlessChange(&sc, ch); cerr != nil {
		return nil, cerr
	}

	m.serverless.Set(sc.Name, sc)
	m.serverlessSettle.Begin(sc.Name, statusModifyingServer, m.opts.Clock.Now(), m.opts.SettleDuration(settle.DefaultCacheModifySettle))
	m.recordEvent(sourceServerlessCache, sc.Name, "Serverless cache modified")

	return m.serverlessView(&sc), nil
}

func (m *Mock) applyServerlessChange(sc *cachedriver.ServerlessCache, ch *cachedriver.ServerlessCacheChange) error {
	if err := applyServerlessEngine(sc, ch); err != nil {
		return err
	}

	if ch.Description != nil {
		if len(*ch.Description) > maxServerlessDescription {
			return invalidValue("Description must be at most %d characters", maxServerlessDescription)
		}

		sc.Description = *ch.Description
	}

	if ch.UsageLimits != nil {
		sc.UsageLimits = mergeLimits(sc.UsageLimits, ch.UsageLimits)
	}

	if ch.SecurityGroupIDs != nil {
		sc.SecurityGroupIDs = slices.Clone(ch.SecurityGroupIDs)
	}

	if ch.SnapshotRetention != nil {
		sc.SnapshotRetention = *ch.SnapshotRetention
	}

	if ch.DailySnapshotTime != nil {
		sc.DailySnapshotTime = *ch.DailySnapshotTime
	}

	return m.applyServerlessUserGroup(sc, ch)
}

// applyServerlessEngine applies an engine or major-version change. Only
// Redis OSS to Valkey is a supported engine change.
func applyServerlessEngine(sc *cachedriver.ServerlessCache, ch *cachedriver.ServerlessCacheChange) error {
	if ch.Engine != "" {
		e := strings.ToLower(ch.Engine)
		if e != sc.Engine && (sc.Engine != engineRedis || e != engineValkey) {
			return invalidParameterCombinationEngine(sc.Engine, e)
		}

		sc.Engine = e
	}

	if ch.MajorEngineVersion != "" {
		sc.MajorEngineVersion, sc.FullEngineVersion = serverlessVersions(sc.Engine, ch.MajorEngineVersion)
	}

	return nil
}

func invalidParameterCombinationEngine(from, to string) error {
	return invalidCombination("the engine of a %s serverless cache cannot be changed to %s", from, to)
}

func (m *Mock) applyServerlessUserGroup(sc *cachedriver.ServerlessCache, ch *cachedriver.ServerlessCacheChange) error {
	switch {
	case ch.RemoveUserGroup:
		sc.UserGroupID = ""
	case ch.UserGroupID != "":
		if sc.Engine == engineMemcachedName {
			return invalidCombination("user groups apply only to Redis OSS and Valkey")
		}

		id := strings.ToLower(ch.UserGroupID)
		if err := m.requireGroupsOfEngine([]string{id}, sc.Engine); err != nil {
			return err
		}

		sc.UserGroupID = id
	}

	return nil
}

func mergeLimits(cur, in *cachedriver.CacheUsageLimits) *cachedriver.CacheUsageLimits {
	out := &cachedriver.CacheUsageLimits{}
	if cur != nil {
		*out = *cur
	}

	if in.DataStorage != nil {
		out.DataStorage = in.DataStorage
	}

	if in.ECPU != nil {
		out.ECPU = in.ECPU
	}

	return out
}

// DeleteServerlessCache deletes a serverless cache, optionally taking a final
// snapshot.
func (m *Mock) DeleteServerlessCache(_ context.Context, name, finalSnapshot string) (*cachedriver.ServerlessCache, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	sc, err := m.availableServerless(name)
	if err != nil {
		return nil, err
	}

	if finalSnapshot != "" {
		snapName := strings.ToLower(finalSnapshot)
		if m.serverlessSnaps.Has(snapName) {
			return nil, serverlessSnapshotExists(snapName)
		}

		if verr := validateRBACID("FinalSnapshotName", snapName); verr != nil {
			return nil, verr
		}

		snap := m.newServerlessSnapshot(snapName, &sc, "")
		m.serverlessSnaps.Set(snapName, snap)
	}

	m.serverless.Delete(sc.Name)
	m.serverlessSettle.Clear(sc.Name)
	delete(m.tagsByARN, sc.ARN)
	m.recordEvent(sourceServerlessCache, sc.Name, "Serverless cache deleted")

	view := m.serverlessView(&sc)
	view.Status = statusDeleting

	return view, nil
}

func (m *Mock) newServerlessSnapshot(name string, sc *cachedriver.ServerlessCache, kms string) cachedriver.ServerlessCacheSnapshot {
	return cachedriver.ServerlessCacheSnapshot{
		Name: name, ARN: "arn:aws:elasticache:" + arnRegion(sc.ARN, m.opts.Region) + ":" + m.opts.AccountID + ":serverlesscachesnapshot:" + name,
		SnapshotType: snapshotTypeManual, Status: statusAvailable, BytesUsed: "0", CreatedAt: m.opts.Clock.Now().UTC(),
		KmsKeyID: orDefault(kms, sc.KmsKeyID), CacheName: sc.Name, Engine: sc.Engine, MajorVersion: sc.MajorEngineVersion,
	}
}

// CreateServerlessCacheSnapshot snapshots an available serverless cache.
func (m *Mock) CreateServerlessCacheSnapshot(
	_ context.Context, name, cacheName, kmsKeyID string, tags map[string]string,
) (*cachedriver.ServerlessCacheSnapshot, error) {
	if err := validateRBACID("ServerlessCacheSnapshotName", name); err != nil {
		return nil, err
	}

	name = strings.ToLower(name)

	m.mu.Lock()
	defer m.mu.Unlock()

	sc, err := m.availableServerless(cacheName)
	if err != nil {
		return nil, err
	}

	if m.serverlessSnaps.Has(name) {
		return nil, serverlessSnapshotExists(name)
	}

	snap := m.newServerlessSnapshot(name, &sc, kmsKeyID)
	m.serverlessSnaps.Set(name, snap)
	m.seedTags(snap.ARN, tags)
	m.recordEvent(sourceServerlessSnapshot, name, "Serverless cache snapshot created")

	return &snap, nil
}

// DescribeServerlessCacheSnapshots lists snapshots filtered by name, source
// cache and type.
func (m *Mock) DescribeServerlessCacheSnapshots(
	_ context.Context, name, cacheName, snapshotType string,
) ([]cachedriver.ServerlessCacheSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if name != "" {
		snap, ok := m.serverlessSnaps.Get(strings.ToLower(name))
		if !ok {
			return nil, serverlessSnapshotNotFound(name)
		}

		return []cachedriver.ServerlessCacheSnapshot{snap}, nil
	}

	cacheName = strings.ToLower(cacheName)
	out := filterServerlessSnapshots(m.serverlessSnaps.SortedValues(), cacheName, snapshotType)

	if cacheName != "" && len(out) == 0 && !m.serverless.Has(cacheName) {
		return nil, serverlessNotFound(cacheName)
	}

	return out, nil
}

func filterServerlessSnapshots(
	all []cachedriver.ServerlessCacheSnapshot, cacheName, snapshotType string,
) []cachedriver.ServerlessCacheSnapshot {
	out := make([]cachedriver.ServerlessCacheSnapshot, 0, len(all))

	for i := range all {
		if (cacheName == "" || all[i].CacheName == cacheName) && (snapshotType == "" || all[i].SnapshotType == snapshotType) {
			out = append(out, all[i])
		}
	}

	return out
}

// DeleteServerlessCacheSnapshot deletes a snapshot.
func (m *Mock) DeleteServerlessCacheSnapshot(_ context.Context, name string) (*cachedriver.ServerlessCacheSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	snap, ok := m.serverlessSnaps.Get(strings.ToLower(name))
	if !ok {
		return nil, serverlessSnapshotNotFound(name)
	}

	if snap.Status != statusAvailable {
		return nil, newFault(cerrors.FailedPrecondition, FaultInvalidServerlessSnapshotState,
			"serverless cache snapshot %q is not available (status %s)", name, snap.Status)
	}

	m.serverlessSnaps.Delete(snap.Name)
	delete(m.tagsByARN, snap.ARN)
	m.recordEvent(sourceServerlessSnapshot, snap.Name, "Serverless cache snapshot deleted")

	snap.Status = statusDeleting

	return &snap, nil
}

// CopyServerlessCacheSnapshot copies a snapshot under a new name.
func (m *Mock) CopyServerlessCacheSnapshot(
	_ context.Context, source, target, kmsKeyID string, tags map[string]string,
) (*cachedriver.ServerlessCacheSnapshot, error) {
	if err := validateRBACID("TargetServerlessCacheSnapshotName", target); err != nil {
		return nil, err
	}

	target = strings.ToLower(target)

	m.mu.Lock()
	defer m.mu.Unlock()

	src, ok := m.serverlessSnaps.Get(strings.ToLower(source))
	if !ok {
		return nil, serverlessSnapshotNotFound(source)
	}

	if src.Status != statusAvailable {
		return nil, newFault(cerrors.FailedPrecondition, FaultInvalidServerlessSnapshotState,
			"serverless cache snapshot %q is not available (status %s)", source, src.Status)
	}

	if m.serverlessSnaps.Has(target) {
		return nil, serverlessSnapshotExists(target)
	}

	dst := src
	dst.Name = target
	dst.ARN = strings.TrimSuffix(src.ARN, src.Name) + target
	dst.CreatedAt = m.opts.Clock.Now().UTC()
	dst.ExportedBucket = ""
	dst.KmsKeyID = orDefault(kmsKeyID, src.KmsKeyID)

	m.serverlessSnaps.Set(target, dst)
	m.seedTags(dst.ARN, tags)
	m.recordEvent(sourceServerlessSnapshot, target, "Serverless cache snapshot copied from "+src.Name)

	return &dst, nil
}

// ExportServerlessCacheSnapshot records an export of a snapshot to S3.
func (m *Mock) ExportServerlessCacheSnapshot(_ context.Context, name, bucket string) (*cachedriver.ServerlessCacheSnapshot, error) {
	if bucket == "" {
		return nil, invalidValue("S3BucketName is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	snap, ok := m.serverlessSnaps.Get(strings.ToLower(name))
	if !ok {
		return nil, serverlessSnapshotNotFound(name)
	}

	if snap.Status != statusAvailable {
		return nil, newFault(cerrors.FailedPrecondition, FaultInvalidServerlessSnapshotState,
			"serverless cache snapshot %q is not available (status %s)", name, snap.Status)
	}

	snap.ExportedBucket = bucket
	m.serverlessSnaps.Set(snap.Name, snap)
	m.recordEvent(sourceServerlessSnapshot, snap.Name, "Serverless cache snapshot exported to "+bucket)

	snap.Status = "exporting"

	return &snap, nil
}
