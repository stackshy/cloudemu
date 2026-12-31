// Package memorystore provides an in-memory mock implementation of GCP Memorystore.
package memorystore

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/netip"
	"path"
	"strconv"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	cacheengine "github.com/stackshy/cloudemu/v2/services/cache/cacheengine"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	defaultRedisPort   = 6379
	defaultNetwork     = "default"
	defaultConnectMode = "DIRECT_PEERING"

	// Real Memorystore Redis instance states (Instance.state enum). The mock
	// stores the terminal READY and overlays the transient states via settle.
	stateCreating = "CREATING"
	stateReady    = "READY"
	stateUpdating = "UPDATING"
)

// Compile-time check that Mock implements driver.Cache.
var _ driver.Cache = (*Mock)(nil)

type cacheItem struct {
	Value     []byte
	ExpiresAt time.Time
	HasTTL    bool
}

type cacheData struct {
	info  driver.CacheInfo
	items *memstore.Store[cacheItem] //clonegen:share
}

// Mock is an in-memory mock implementation of GCP Memorystore.
type Mock struct {
	// mu makes each create, update and instance verb one step with the checks
	// it reads.
	mu sync.RWMutex

	// caches is keyed by full resource name, or by short id for a cache created
	// under one. See find.

	// engineOps holds an instance while its real Redis is removed,
	// so no engine call runs under mu.
	engineOps idempotency.Keys

	caches *memstore.Store[*cacheData]

	// instSettle overlays a transient CREATING / UPDATING window (keyed by the
	// instance self-link) over an instance's stored READY status so create/update
	// report the real GCP intermediate state before settling. It is a no-op
	// unless config.Options.AsyncSettle is set (SettleDuration returns 0 →
	// inactive window → historical synchronous behavior). The Set has its own lock.
	instSettle *settle.Set

	// creating holds the creates in flight by name, with the addresses each one
	// claimed. Guarded by mu.
	creating map[string]pendingCreate

	opts       *config.Options
	monitoring mondriver.Monitoring
	storage    objectStore
	networking networkReader

	writes *memstore.Counter // of the whole state, for Generation
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

//nolint:unparam // value kept as parameter for API consistency with other service emitMetric helpers.
func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{
		{
			Namespace:  "redis.googleapis.com",
			MetricName: metricName,
			Value:      value,
			Unit:       "1", // every metric here is a count, unit "1" in Cloud Monitoring
			Dimensions: dims,
			Timestamp:  m.opts.Clock.Now(),
		},
	})
}

// New creates a new Memorystore mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:     writes,
		caches:     memstore.New[*cacheData](counted),
		instSettle: settle.NewSet(),
		creating:   map[string]pendingCreate{},
		opts:       opts,
	}
}

// settleStatus overlays an instance's settle window (if any, keyed by self-link)
// onto its stored terminal status: the transient value while the window is
// active and unelapsed, otherwise final. Absent window → final.
func (m *Mock) settleStatus(selfLink, final string) string {
	return m.instSettle.State(selfLink, m.opts.Clock.Now(), final)
}

// resourceName is the full name of an instance.
func resourceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/instances/" + id
}

// find returns the cache a name addresses and its store key. An instance id is
// unique per project and location, so an instance created through the API is
// keyed by its full resource name. A portable caller may use a short id: a full
// name also finds a cache stored under its short id when the project and
// location do not contradict it, and a short id finds the one instance that has
// it. The caller holds mu.
func (m *Mock) find(name string) (string, *cacheData, error) {
	if cd, ok := m.caches.Get(name); ok {
		return name, cd, nil
	}

	if id, parent := splitName(name); parent != "" {
		if cd, ok := m.caches.Get(id); ok && inParent(&cd.info, parent) {
			return id, cd, nil
		}

		return "", nil, errors.Newf(errors.NotFound, "instance %s not found", name)
	}

	var matches []string

	for _, key := range m.caches.Keys() {
		if id, parent := splitName(key); parent != "" && id == name {
			matches = append(matches, key)
		}
	}

	switch len(matches) {
	case 0:
		return "", nil, errors.Newf(errors.NotFound, "cache %q not found", name)
	case 1:
		cd, _ := m.caches.Get(matches[0])

		return matches[0], cd, nil
	default:
		return "", nil, errors.Newf(errors.FailedPrecondition,
			"cache name %q matches %d instances: use the full resource name", name, len(matches))
	}
}

// dataCache is find for the data plane, which does not hold mu.
func (m *Mock) dataCache(name string) (*cacheData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.instanceCache(name)
}

// pendingCreate is a create that has not stored its instance yet. info holds
// the project and location it asked for.
type pendingCreate struct {
	info      driver.CacheInfo
	addresses addressClaim
}

// creatingName applies the same aliases as find to the creates in flight. The
// caller holds mu.
func (m *Mock) creatingName(name string) bool {
	if _, ok := m.creating[name]; ok {
		return true
	}

	if id, parent := splitName(name); parent != "" {
		pending, ok := m.creating[id]

		return ok && inParent(&pending.info, parent)
	}

	for key := range m.creating {
		if id, parent := splitName(key); parent != "" && id == name {
			return true
		}
	}

	return false
}

// reserve claims a name for a create in flight.
func (m *Mock) reserve(cfg *driver.CacheConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, _, err := m.find(cfg.Name); !errors.IsNotFound(err) || m.creatingName(cfg.Name) {
		return errors.Newf(errors.AlreadyExists, "cache %q already exists", cfg.Name)
	}

	m.creating[cfg.Name] = pendingCreate{info: driver.CacheInfo{Scope: cfg.Scope, Tags: maps.Clone(cfg.Tags)}}

	return nil
}

func (m *Mock) unreserve(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.creating, name)
}

// instanceKind resolves the engine, tier and version a create asks for. The API
// requires a tier, so a request with Redis settings has to name one; a portable
// request without them gets BASIC.
func instanceKind(cfg *driver.CacheConfig) (engine, tier, version string, err error) {
	engine, tier, version = cfg.Engine, cfg.NodeType, cfg.EngineVersion

	if engine == "" {
		engine = engineRedis
	}

	if tier == "" {
		if cfg.Redis != nil {
			return "", "", "", errors.Newf(errors.InvalidArgument, "tier is required: must be %s or %s", tierBasic, tierStandardHA)
		}

		tier = tierBasic
	}

	if version == "" && engine == engineRedis {
		version = defaultRedisVersion
	}

	return engine, tier, version, validateInstance(tier, version, engine)
}

// CreateCache creates a new Memorystore instance.
//
//cloudemu:operation lro
func (m *Mock) CreateCache(ctx context.Context, cfg driver.CacheConfig) (*driver.CacheInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "cache name is required")
	}

	if err := checkInstanceID(cfg.Name); err != nil {
		return nil, err
	}

	// Hold the name while the engine starts so a concurrent create of the same
	// name fails before it provisions anything.
	if err := m.reserve(&cfg); err != nil {
		return nil, err
	}

	defer m.unreserve(cfg.Name)

	engine, tier, version, err := instanceKind(&cfg)
	if err != nil {
		return nil, err
	}

	policy, err := m.maintenancePolicy(cfg.MaintenancePolicy, nil)
	if err != nil {
		return nil, err
	}

	var spec *driver.RedisSpec

	if engine == engineRedis {
		if spec, err = resolveSpec(cfg.Redis, nil, tier, version, m.opts.Clock.Now()); err != nil {
			return nil, err
		}
	}

	// A library caller may name the network in the reserved tags.
	if spec != nil {
		spec.AuthorizedNetwork = cmp.Or(spec.AuthorizedNetwork, cfg.Tags[driver.RedisNetworkTag])
		spec.ConnectMode = cmp.Or(spec.ConnectMode, cfg.Tags[driver.RedisConnectModeTag])
	}

	tags := make(map[string]string, len(cfg.Tags))
	maps.Copy(tags, cfg.Tags)

	if err := checkRequest(spec, tags, tier); err != nil {
		return nil, err
	}

	host, err := m.assignAddresses(ctx, cfg.Name, cfg.Scope.Project, spec)
	if err != nil {
		return nil, err
	}

	selfLink := cfg.Name
	if _, parent := splitName(cfg.Name); parent == "" {
		selfLink = idgen.GCPID(m.opts.ProjectID, "instances", cfg.Name)
	}

	endpoint := fmt.Sprintf("%s:%d", host, redisPort(spec))

	serverCAs, err := serverCACerts(spec, m.opts.Clock.Now())
	if err != nil {
		return nil, err
	}

	info := driver.CacheInfo{
		Name:          selfLink,
		EngineVersion: version,
		Scope:         cfg.Scope,
		NodeType:      tier,
		Engine:        engine,
		Status:        stateReady,
		Endpoint:      endpoint,
		CreatedAt:     m.opts.Clock.Now().UTC().Format(time.RFC3339),
		Tags:          tags,

		MaintenancePolicy: policy,
		Redis:             spec,
		ServerCACerts:     serverCAs,
	}

	setAuth(&info, cfg.AuthEnabled)

	// Opt-in: back the cache with a real Redis, replacing the synthetic endpoint
	// with the real host:port a client connects to.
	if err := cacheengine.ProvisionWithToken(ctx, m.opts.CacheEngine, &info, info.PrimaryKey); err != nil {
		return nil, err
	}

	cd := &cacheData{
		info:  info,
		items: memstore.New[cacheItem](memstore.WithCounter(m.writes)),
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.caches.Set(cfg.Name, cd)

	// Under AsyncSettle a fresh instance reports CREATING until the window
	// elapses, matching real Memorystore (instances.create → CREATING → READY).
	// With the default (AsyncSettle off) SettleDuration is 0 → inactive window →
	// READY immediately, so nothing changes for existing callers.
	m.instSettle.Begin(selfLink, stateCreating, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultCacheSettle))

	return m.view(cd), nil
}

// DeleteCache deletes a Memorystore instance by name.
//
//cloudemu:operation lro
func (m *Mock) DeleteCache(ctx context.Context, name string) error {
	id, _ := splitName(name)

	release := m.engineOps.HoldKeys(ctx, id)
	defer release()

	m.mu.Lock()

	key, cd, err := m.find(name)
	if err != nil {
		m.mu.Unlock()

		return err
	}

	info := cd.info
	m.caches.Delete(key)
	m.instSettle.Clear(info.Name)
	m.mu.Unlock()

	// Tear down the real cache server backing the instance, if any.
	cacheengine.Release(ctx, m.opts.CacheEngine, &info, m.opts.EngineTeardownFailed)

	return nil
}

// storedInfo returns a copy of the info of the instance called name.
func (m *Mock) storedInfo(name string) (driver.CacheInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cd, err := m.instanceCache(name)
	if err != nil {
		return driver.CacheInfo{}, err
	}

	return cd.info, nil
}

// GetCache retrieves information about a Memorystore instance.
func (m *Mock) GetCache(_ context.Context, name string) (*driver.CacheInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cd, err := m.instanceCache(name)
	if err != nil {
		return nil, err
	}

	return m.view(cd), nil
}

// view returns a copy of a cache's info with the settle window and the defaults
// of the network fields applied. The caller holds mu.
func (m *Mock) view(cd *cacheData) *driver.CacheInfo {
	result := cd.Clone()
	result.info.Status = m.settleStatus(cd.info.Name, result.info.Status)

	if result.info.Tags == nil {
		result.info.Tags = make(map[string]string)
	}

	spec := result.info.Redis
	if spec == nil {
		spec = &driver.RedisSpec{}
	}

	result.info.AuthorizedNetwork = cmp.Or(spec.AuthorizedNetwork, defaultNetwork)
	result.info.ConnectMode = cmp.Or(spec.ConnectMode, defaultConnectMode)

	return &result.info
}

// ListCaches lists all Memorystore instances.
func (m *Mock) ListCaches(_ context.Context, filter scope.Scope) ([]driver.CacheInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	all := m.caches.SortedValues()

	caches := make([]driver.CacheInfo, 0, len(all))
	for _, cd := range all {
		if !cd.info.Scope.Matches(filter) {
			continue
		}

		caches = append(caches, *m.view(cd))
	}

	return caches, nil
}

// updateSubnets lists the subnet ranges of the network of an instance whose
// update names a secondary range, which has to stay clear of them.
func (m *Mock) updateSubnets(ctx context.Context, cfg *driver.CacheConfig) ([]netip.Prefix, error) {
	if cfg.Redis == nil || cfg.Redis.SecondaryIPRange == "" {
		return nil, nil
	}

	info, err := m.GetCache(ctx, cfg.Name)
	if err != nil {
		return nil, err
	}

	return m.subnetRanges(ctx, m.instanceNetwork(cfg.Name, info.Scope.Project, info.Redis))
}

// updatedSpec is the Redis spec an instance has after an update. The caller holds
// mu and passes the subnet ranges of the instance's network.
func (m *Mock) updatedSpec(
	key string, info *driver.CacheInfo, req *driver.RedisSpec, subnets []netip.Prefix,
) (*driver.RedisSpec, error) {
	if info.Engine != engineRedis || (req == nil && info.Redis != nil) {
		return info.Redis, nil
	}

	spec, err := resolveSpec(req, info.Redis, info.NodeType, effectiveVersion(info), m.opts.Clock.Now())
	if err != nil {
		return nil, err
	}

	return spec, m.changeSecondaryRange(key, info, spec, subnets)
}

// UpdateCache replaces the mutable fields of an existing cache, using ARM
// CreateOrUpdate-on-existing semantics (node type and tags come from the
// request; identity, endpoint, and CreatedAt are preserved).
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateCache(ctx context.Context, cfg driver.CacheConfig) (*driver.CacheInfo, error) {
	id, _ := splitName(cfg.Name)

	release := m.engineOps.HoldKeys(ctx, id)
	defer release()

	subnets, err := m.updateSubnets(ctx, &cfg)
	if err != nil {
		return nil, err
	}

	out, err := m.updateInstance(&cfg, subnets)
	if err != nil || cfg.AuthEnabled == nil {
		return out, err
	}

	info, err := m.storedInfo(cfg.Name)
	if err != nil {
		return nil, err
	}

	// A real Redis asks for the AUTH string from now on, or stops asking.
	if err := cacheengine.ProvisionWithToken(ctx, m.opts.CacheEngine, &info, info.PrimaryKey); err != nil {
		return nil, err
	}

	return out, nil
}

func (m *Mock) updateInstance(
	cfg *driver.CacheConfig, subnets []netip.Prefix,
) (*driver.CacheInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key, cd, err := m.find(cfg.Name)
	if err != nil {
		return nil, err
	}

	// Validate everything before changing anything.
	if cfg.NodeType != "" && cfg.NodeType != cd.info.NodeType {
		return nil, errors.Newf(errors.InvalidArgument,
			"tier cannot be changed from %s to %s", cd.info.NodeType, cfg.NodeType)
	}

	if err := checkLabels(cfg.Tags, cd.info.Tags); err != nil {
		return nil, err
	}

	spec, err := m.updatedSpec(key, &cd.info, cfg.Redis, subnets)
	if err != nil {
		return nil, err
	}

	cd = cd.Clone()

	if cfg.MaintenancePolicy != nil {
		policy, err := m.maintenancePolicy(cfg.MaintenancePolicy, cd.info.MaintenancePolicy)
		if err != nil {
			return nil, err
		}

		cd.info.MaintenancePolicy = policy
	}

	cd.info.Redis = spec

	if cfg.Tags != nil {
		cd.info.Tags = maps.Clone(cfg.Tags)
	}

	if !cfg.Scope.IsZero() {
		cd.info.Scope = cfg.Scope
	}

	setAuth(&cd.info, cfg.AuthEnabled)
	m.caches.Set(key, cd)

	// Under AsyncSettle an updated instance briefly reports UPDATING before
	// settling back to READY, matching real Memorystore (instances.patch →
	// UPDATING → READY); a no-op when settle is off.
	m.beginTransition(cd, stateUpdating)

	return m.view(cd), nil
}

// Set stores a value in the cache with an optional TTL.
func (m *Mock) Set(ctx context.Context, cacheName, key string, value []byte, ttl time.Duration) error {
	cd, err := m.dataCache(cacheName)
	if err != nil {
		return err
	}

	data := make([]byte, len(value))
	copy(data, value)

	item := cacheItem{Value: data}

	if ttl > 0 {
		item.ExpiresAt = m.opts.Clock.Now().Add(ttl)
		item.HasTTL = true
	}

	cd.items.Set(key, item)

	dims := map[string]string{"instance_id": cacheName}
	m.emitMetric(ctx, "commands/set", 1, dims)
	m.emitMetric(ctx, "commands/total", 1, dims)

	return nil
}

// Get retrieves a value from the cache.
func (m *Mock) Get(ctx context.Context, cacheName, key string) (*driver.Item, error) {
	cd, err := m.dataCache(cacheName)
	if err != nil {
		return nil, err
	}

	item, ok := cd.items.Get(key)
	if !ok {
		dims := map[string]string{"instance_id": cacheName}
		m.emitMetric(ctx, "stats/cache_miss_count", 1, dims)
		m.emitMetric(ctx, "commands/get", 1, dims)
		m.emitMetric(ctx, "commands/total", 1, dims)

		return nil, errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	now := m.opts.Clock.Now()
	if item.HasTTL && now.After(item.ExpiresAt) {
		cd.items.Delete(key)

		dims := map[string]string{"instance_id": cacheName}
		m.emitMetric(ctx, "stats/cache_miss_count", 1, dims)
		m.emitMetric(ctx, "commands/get", 1, dims)
		m.emitMetric(ctx, "commands/total", 1, dims)

		return nil, errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	data := make([]byte, len(item.Value))
	copy(data, item.Value)

	result := &driver.Item{
		Key:   key,
		Value: data,
	}

	if item.HasTTL {
		result.TTL = item.ExpiresAt.Sub(now)
		result.ExpiresAt = item.ExpiresAt
	}

	dims := map[string]string{"instance_id": cacheName}
	m.emitMetric(ctx, "stats/cache_hit_count", 1, dims)
	m.emitMetric(ctx, "commands/get", 1, dims)
	m.emitMetric(ctx, "commands/total", 1, dims)

	return result, nil
}

// Delete removes a value from the cache.
func (m *Mock) Delete(ctx context.Context, cacheName, key string) error {
	cd, err := m.dataCache(cacheName)
	if err != nil {
		return err
	}

	if !cd.items.Delete(key) {
		return errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	m.emitMetric(ctx, "commands/total", 1, map[string]string{"instance_id": cacheName})

	return nil
}

// Keys returns all keys matching the given pattern in the cache.
func (m *Mock) Keys(_ context.Context, cacheName, pattern string) ([]string, error) {
	cd, err := m.dataCache(cacheName)
	if err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now()
	allKeys := cd.items.Keys()

	var matched []string

	for _, key := range allKeys {
		item, ok := cd.items.Get(key)
		if !ok {
			continue
		}

		if item.HasTTL && now.After(item.ExpiresAt) {
			cd.items.Delete(key)

			continue
		}

		if matchPattern(pattern, key) {
			matched = append(matched, key)
		}
	}

	if matched == nil {
		matched = []string{}
	}

	return matched, nil
}

// FlushAll removes all items from the cache.
func (m *Mock) FlushAll(_ context.Context, cacheName string) error {
	cd, err := m.dataCache(cacheName)
	if err != nil {
		return err
	}

	cd.items.Clear()

	return nil
}

// Expire sets a TTL on an existing key.
func (m *Mock) Expire(_ context.Context, cacheName, key string, ttl time.Duration) error {
	cd, err := m.dataCache(cacheName)
	if err != nil {
		return err
	}

	item, ok := cd.items.Get(key)
	if !ok || (item.HasTTL && m.opts.Clock.Now().After(item.ExpiresAt)) {
		return errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	item.HasTTL = true
	item.ExpiresAt = m.opts.Clock.Now().Add(ttl)
	cd.items.Set(key, item)

	return nil
}

// GetTTL returns the remaining TTL for a key. Returns -1 if the key has no TTL.
func (m *Mock) GetTTL(_ context.Context, cacheName, key string) (time.Duration, error) {
	cd, err := m.dataCache(cacheName)
	if err != nil {
		return 0, err
	}

	item, ok := cd.items.Get(key)
	if !ok || (item.HasTTL && m.opts.Clock.Now().After(item.ExpiresAt)) {
		return 0, errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	if !item.HasTTL {
		return -1, nil
	}

	return item.ExpiresAt.Sub(m.opts.Clock.Now()), nil
}

// Persist removes the TTL from a key, making it persistent.
func (m *Mock) Persist(_ context.Context, cacheName, key string) error {
	cd, err := m.dataCache(cacheName)
	if err != nil {
		return err
	}

	item, ok := cd.items.Get(key)
	if !ok || (item.HasTTL && m.opts.Clock.Now().After(item.ExpiresAt)) {
		return errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	item.HasTTL = false
	item.ExpiresAt = time.Time{}
	cd.items.Set(key, item)

	return nil
}

// Incr atomically increments the integer value of a key by 1.
func (m *Mock) Incr(ctx context.Context, cacheName, key string) (int64, error) {
	return m.IncrBy(ctx, cacheName, key, 1)
}

// IncrBy atomically increments the integer value of a key by delta.
func (m *Mock) IncrBy(ctx context.Context, cacheName, key string, delta int64) (int64, error) {
	cd, err := m.dataCache(cacheName)
	if err != nil {
		return 0, err
	}

	newVal, err := applyDelta(cd, key, delta, m.opts.Clock.Now())
	if err != nil {
		return 0, err
	}

	m.emitMetric(ctx, "commands/total", 1, map[string]string{"instance_id": cacheName})

	return newVal, nil
}

// Decr atomically decrements the integer value of a key by 1.
func (m *Mock) Decr(ctx context.Context, cacheName, key string) (int64, error) {
	return m.DecrBy(ctx, cacheName, key, 1)
}

// DecrBy atomically decrements the integer value of a key by delta.
func (m *Mock) DecrBy(ctx context.Context, cacheName, key string, delta int64) (int64, error) {
	cd, err := m.dataCache(cacheName)
	if err != nil {
		return 0, err
	}

	newVal, err := applyDelta(cd, key, -delta, m.opts.Clock.Now())
	if err != nil {
		return 0, err
	}

	m.emitMetric(ctx, "commands/total", 1, map[string]string{"instance_id": cacheName})

	return newVal, nil
}

func applyDelta(cd *cacheData, key string, delta int64, now time.Time) (int64, error) {
	item, ok := cd.items.Get(key)

	var current int64

	if ok && (!item.HasTTL || !now.After(item.ExpiresAt)) {
		val, err := strconv.ParseInt(string(item.Value), 10, 64)
		if err != nil {
			return 0, errors.New(errors.InvalidArgument, "value is not an integer")
		}

		current = val
	}

	newVal := current + delta
	newItem := cacheItem{
		Value: []byte(strconv.FormatInt(newVal, 10)),
	}

	if ok && item.HasTTL && !now.After(item.ExpiresAt) {
		newItem.HasTTL = true
		newItem.ExpiresAt = item.ExpiresAt
	}

	cd.items.Set(key, newItem)

	return newVal, nil
}

// matchPattern matches a key against a glob-like pattern.
// Supports full glob syntax including middle wildcards like "user:*:session".
func matchPattern(pattern, key string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}

	matched, err := path.Match(pattern, key)
	if err != nil {
		return false
	}

	return matched
}
