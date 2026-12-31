package memorystore

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	tierBasic      = "BASIC"
	tierStandardHA = "STANDARD_HA"

	// defaultRedisVersion is what a create without redisVersion gets.
	engineRedis = "redis"

	redis40 = "REDIS_4_0"
	redis50 = "REDIS_5_0"
	redis6x = "REDIS_6_X"
	redis70 = "REDIS_7_0"

	// defaultRedisVersion is used when a create names none.
	defaultRedisVersion = redis70

	maxPolicyDescription = 512

	stateImporting   = "IMPORTING"
	stateFailingOver = "FAILING_OVER"

	rescheduleSpecificTime = "SPECIFIC_TIME"

	gcsScheme = "gs://"

	// rdbMagic opens every Redis RDB file. An export appends rdbMarker and the
	// items as JSON, which is the only payload an import can read back.
	rdbMagic  = "REDIS"
	rdbMarker = "-CLOUDEMU\n"
)

var _ driver.RedisInstanceOps = (*Mock)(nil)

// redisVersions lists the supported versions from oldest to newest.
//
//nolint:gochecknoglobals // immutable lookup table
var redisVersions = []string{"REDIS_3_2", redis40, redis50, redis6x, defaultRedisVersion, "REDIS_7_2"}

// objectStore is the slice of Cloud Storage that export and import use.
type objectStore interface {
	PutObject(ctx context.Context, bucket, key string, data []byte, contentType string, metadata map[string]string) error
	GetObject(ctx context.Context, bucket, key string) (*storagedriver.Object, error)
}

// SetStorage wires the Cloud Storage backend that export writes to and import
// reads from. Without it both verbs only validate the request.
func (m *Mock) SetStorage(s objectStore) {
	m.storage = s
}

func validateTier(tier string) error {
	if tier != tierBasic && tier != tierStandardHA {
		return errors.Newf(errors.InvalidArgument, "invalid tier %q: must be %s or %s", tier, tierBasic, tierStandardHA)
	}

	return nil
}

func validateInstance(tier, version, engine string) error {
	if err := validateTier(tier); err != nil {
		return err
	}

	if engine == engineRedis && !slices.Contains(redisVersions, version) {
		return errors.Newf(errors.InvalidArgument, "unsupported redis version %q", version)
	}

	return nil
}

// maintenancePolicy checks a requested policy and stamps its times, keeping the
// create time of the policy it replaces. A nil or empty request means none.
func (m *Mock) maintenancePolicy(req, old *driver.RedisMaintenancePolicy) (*driver.RedisMaintenancePolicy, error) {
	if req == nil || (req.Description == "" && len(req.WeeklyWindows) == 0) {
		return nil, nil
	}

	if utf8.RuneCountInString(req.Description) > maxPolicyDescription {
		return nil, errors.Newf(errors.InvalidArgument,
			"maintenance policy description is longer than %d characters", maxPolicyDescription)
	}

	// The API takes exactly one weekly window today.
	if len(req.WeeklyWindows) != 1 {
		return nil, errors.New(errors.InvalidArgument, "maintenance policy needs exactly one weeklyMaintenanceWindow")
	}

	if err := validateWindow(req.WeeklyWindows[0]); err != nil {
		return nil, err
	}

	policy := clonePolicy(req)
	policy.UpdateTime = m.opts.Clock.Now().UTC().Format(time.RFC3339Nano)
	policy.CreateTime = policy.UpdateTime

	if old != nil {
		policy.CreateTime = old.CreateTime
	}

	return policy, nil
}

func validateWindow(w driver.RedisMaintenanceWindow) error {
	const maxHour, maxMinute, maxNanos = 23, 59, 999_999_999

	switch w.Day {
	case "MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY", "SATURDAY", "SUNDAY":
	default:
		return errors.Newf(errors.InvalidArgument, "invalid maintenance window day %q", w.Day)
	}

	inRange := func(v, limit int) bool { return v >= 0 && v <= limit }

	if !inRange(w.Hours, maxHour) || !inRange(w.Minutes, maxMinute) ||
		!inRange(w.Seconds, maxMinute) || !inRange(w.Nanos, maxNanos) {
		return errors.New(errors.InvalidArgument, "invalid maintenance window startTime")
	}

	return nil
}

func clonePolicy(p *driver.RedisMaintenancePolicy) *driver.RedisMaintenancePolicy {
	if p == nil {
		return nil
	}

	out := *p
	out.WeeklyWindows = slices.Clone(p.WeeklyWindows)

	return &out
}

// setAuth turns AUTH on or off. Turning it on mints an AUTH string, which stays
// stable until AUTH is turned off.
func setAuth(info *driver.CacheInfo, enabled *bool) {
	if enabled == nil {
		return
	}

	info.AuthTokenEnabled = *enabled

	switch {
	case !*enabled:
		info.PrimaryKey = ""
	case info.PrimaryKey == "":
		info.PrimaryKey = idgen.UUID()
	}
}

// effectiveVersion is the instance's Redis version. An instance with none, which
// only an engine other than Redis has, compares as REDIS_6_X.
func effectiveVersion(info *driver.CacheInfo) string {
	if info.EngineVersion == "" {
		return redis6x
	}

	return info.EngineVersion
}

// beginTransition reports state for the settle window. The caller holds mu.
func (m *Mock) beginTransition(cd *cacheData, state string) {
	m.instSettle.Begin(cd.info.Name, state, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultCacheModifySettle))
}

// splitName reads the id and the parent from the full name of an instance,
// projects/{p}/locations/{l}/instances/{id}. Any other name is an id.
func splitName(name string) (id, parent string) {
	parent, id, ok := strings.Cut(name, "/instances/")
	if !ok || !strings.HasPrefix(parent, "projects/") || !strings.Contains(parent, "/locations/") {
		return name, ""
	}

	return id, parent
}

// inParent reports whether an instance is in the project and location of parent.
// One made through the Go API may have neither and is in all of them.
func inParent(info *driver.CacheInfo, parent string) bool {
	project, location, _ := strings.Cut(strings.TrimPrefix(parent, "projects/"), "/locations/")
	owner, home := info.Scope.Project, info.Tags[driver.RedisLocationTag]

	return (owner == "" || owner == project) && (home == "" || home == location)
}

// instanceCache returns the cache an operation names, by id or by full name.
// Instances are stored by id, so a full name of another project or location
// names none. The transient states under AsyncSettle do not block it: the
// operation that started them was already reported done, so a client is
// entitled to act on the instance. The caller holds mu.
func (m *Mock) instanceCache(name string) (*cacheData, error) {
	id, parent := splitName(name)

	cd, ok := m.caches.Get(id)
	if parent == "" && !ok {
		return nil, errors.Newf(errors.NotFound, "cache %q not found", name)
	}

	if parent != "" && (!ok || !inParent(&cd.info, parent)) {
		return nil, errors.Newf(errors.NotFound, "instance %s not found", name)
	}

	return cd, nil
}

// store puts back the changed cache an operation names. The caller holds mu.
func (m *Mock) store(name string, cd *cacheData) {
	id, _ := splitName(name)
	m.caches.Set(id, cd)
}

// UpgradeRedisVersion moves an instance to a newer Redis version.
//
//cloudemu:operation lro
func (m *Mock) UpgradeRedisVersion(_ context.Context, name, version string) (*driver.CacheInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cd, err := m.instanceCache(name)
	if err != nil {
		return nil, err
	}

	current := effectiveVersion(&cd.info)

	target := slices.Index(redisVersions, version)
	if target < 0 {
		return nil, errors.Newf(errors.InvalidArgument, "unsupported redis version %q", version)
	}

	if target <= slices.Index(redisVersions, current) {
		return nil, errors.Newf(errors.InvalidArgument, "cannot upgrade from %s to %s: the target must be newer", current, version)
	}

	cd = cd.Clone()
	cd.info.EngineVersion = version
	m.store(name, cd)
	m.beginTransition(cd, stateUpdating)

	return m.view(cd), nil
}

// FailoverCache moves the primary of a STANDARD_HA instance to its other zone.
//
//cloudemu:operation lro
func (m *Mock) FailoverCache(_ context.Context, name, dataProtectionMode string) (*driver.CacheInfo, error) {
	switch dataProtectionMode {
	case "", "DATA_PROTECTION_MODE_UNSPECIFIED", "LIMITED_DATA_LOSS", "FORCE_DATA_LOSS":
	default:
		return nil, errors.Newf(errors.InvalidArgument, "invalid dataProtectionMode %q", dataProtectionMode)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cd, err := m.instanceCache(name)
	if err != nil {
		return nil, err
	}

	if cd.info.NodeType != tierStandardHA {
		return nil, errors.New(errors.FailedPrecondition, "failover is only supported on STANDARD_HA instances")
	}

	cd = cd.Clone()
	cd.info.FailedOver = !cd.info.FailedOver
	m.store(name, cd)
	m.beginTransition(cd, stateFailingOver)

	return m.view(cd), nil
}

// RescheduleMaintenance validates the request. cloudemu never schedules
// maintenance, so there is nothing to move.
func (m *Mock) RescheduleMaintenance(_ context.Context, name, rescheduleType, scheduleTime string) (*driver.CacheInfo, error) {
	switch rescheduleType {
	case "IMMEDIATE", "NEXT_AVAILABLE_WINDOW":
	case rescheduleSpecificTime:
		if _, err := time.Parse(time.RFC3339, scheduleTime); err != nil {
			return nil, errors.New(errors.InvalidArgument, "scheduleTime must be an RFC 3339 timestamp when rescheduleType is SPECIFIC_TIME")
		}
	default:
		return nil, errors.Newf(errors.InvalidArgument, "invalid rescheduleType %q", rescheduleType)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, err := m.instanceCache(name); err != nil {
		return nil, err
	}

	id, _ := splitName(name)

	return nil, errors.Newf(errors.FailedPrecondition, "instance %q has no scheduled maintenance", id)
}

// AuthString returns the instance's AUTH string, empty when AUTH is disabled.
func (m *Mock) AuthString(_ context.Context, name string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cd, err := m.instanceCache(name)
	if err != nil {
		return "", err
	}

	return cd.info.PrimaryKey, nil
}

func parseGCSURI(uri string) (bucket, key string, err error) {
	rest, ok := strings.CutPrefix(uri, gcsScheme)
	if ok {
		bucket, key, ok = strings.Cut(rest, "/")
	}

	if !ok || bucket == "" || key == "" {
		return "", "", errors.Newf(errors.InvalidArgument, "invalid Cloud Storage URI %q: want gs://bucket/object", uri)
	}

	return bucket, key, nil
}

// ExportCache writes the instance data to Cloud Storage, overwriting any object
// already there.
//
//cloudemu:operation lro
func (m *Mock) ExportCache(ctx context.Context, name, uri string) (*driver.CacheInfo, error) {
	bucket, key, err := parseGCSURI(uri)
	if err != nil {
		return nil, err
	}

	// mu is released before the write: storage can fire triggers that read
	// this mock.
	info, items, err := m.dumpItems(name)
	if err != nil || m.storage == nil {
		return info, err
	}

	data := append([]byte(rdbMagic+rdbMarker), items...)
	if err := m.storage.PutObject(ctx, bucket, key, data, "application/octet-stream", nil); err != nil {
		return nil, err
	}

	return info, nil
}

func (m *Mock) dumpItems(name string) (*driver.CacheInfo, []byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cd, err := m.instanceCache(name)
	if err != nil {
		return nil, nil, err
	}

	items, err := cd.items.Snapshot()
	if err != nil {
		return nil, nil, errors.Newf(errors.Internal, "export instance data: %v", err)
	}

	return m.view(cd), items, nil
}

// ImportCache replaces the instance data with an RDB file from Cloud Storage.
// Only files written by ExportCache carry keys cloudemu can read; any other RDB
// file leaves the instance empty.
//
//cloudemu:operation lro
func (m *Mock) ImportCache(ctx context.Context, name, uri string) (*driver.CacheInfo, error) {
	bucket, key, err := parseGCSURI(uri)
	if err != nil {
		return nil, err
	}

	// Report a missing or busy instance before reading the file.
	if _, _, err = m.dumpItems(name); err != nil {
		return nil, err
	}

	var items map[string]cacheItem

	if m.storage != nil {
		if items, err = m.loadRDB(ctx, bucket, key); err != nil {
			return nil, err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cd, err := m.instanceCache(name)
	if err != nil {
		return nil, err
	}

	// Refill the store in place: data-plane calls hold it without mu.
	cd.items.Clear()

	for k, v := range items {
		cd.items.Set(k, v)
	}

	m.beginTransition(cd, stateImporting)

	return m.view(cd), nil
}

func (m *Mock) loadRDB(ctx context.Context, bucket, key string) (map[string]cacheItem, error) {
	obj, err := m.storage.GetObject(ctx, bucket, key)
	if err != nil {
		return nil, err
	}

	if !bytes.HasPrefix(obj.Data, []byte(rdbMagic)) {
		return nil, errors.Newf(errors.InvalidArgument, "gs://%s/%s is not a Redis RDB file", bucket, key)
	}

	payload, ours := bytes.CutPrefix(obj.Data, []byte(rdbMagic+rdbMarker))
	if !ours {
		return nil, nil
	}

	var items map[string]cacheItem
	if err := json.Unmarshal(payload, &items); err != nil {
		return nil, errors.Newf(errors.InvalidArgument, "gs://%s/%s is a damaged export: %v", bucket, key, err)
	}

	return items, nil
}
