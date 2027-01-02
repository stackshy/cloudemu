// Package cache provides an in-memory mock implementation of Azure Cache for Redis.
package cache

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	stderrors "errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	cacheengine "github.com/stackshy/cloudemu/v2/services/cache/cacheengine"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// What a cache gets when its request names none.
const (
	defaultLocation      = "eastus"
	defaultRedisVersion  = "6.0"
	defaultResourceGroup = "default"
)

// The metrics of a data-plane command.
const (
	metricCommandsProcessed = "TotalCommandsProcessed"
	metricGetCommands       = "GetCommands"
	metricCacheMisses       = "CacheMisses"
)

const defaultRedisSSLPort = 6380

// Azure Cache for Redis create-time defaults. Real Azure persists and returns
// these on every cache even when the create request omits them, so a client
// that reads them back (or an SDK caller dereferencing the pointer) sees the
// same values it would against the real service rather than a null.
const (
	// defaultEnableNonSSLPort is the enableNonSslPort default (false: the
	// non-SSL 6379 port is disabled unless explicitly enabled).
	defaultEnableNonSSLPort = false
	// defaultPublicNetworkAccess is the publicNetworkAccess default (Enabled).
	defaultPublicNetworkAccess = "Enabled"
)

// accessKeyBytes is the byte length of a generated Redis access key before
// base64 encoding; 32 bytes encodes to the 44-character key real Azure returns.
const accessKeyBytes = 32

// Compile-time checks that Mock implements driver.Cache and the optional
// Azure access-key capability.
var (
	_ driver.Cache      = (*Mock)(nil)
	_ driver.AccessKeys = (*Mock)(nil)
)

type cacheItem struct {
	Value     []byte
	ExpiresAt time.Time
	HasTTL    bool
}

type cacheData struct {
	info  driver.CacheInfo
	items *memstore.Store[cacheItem]
	// patch and fw are the cache's patch schedule and firewall rules. They are
	// never mutated in place: a writer clones them inside caches.Update.
	patch []driver.PatchScheduleEntry
	fw    map[string]driver.FirewallRule
}

// Mock is an in-memory mock implementation of Azure Cache for Redis.
type Mock struct {
	containers.Reporter

	caches     *memstore.Store[*cacheData]
	opts       *config.Options
	monitoring mondriver.Monitoring

	writes *memstore.Counter // of the whole state, for Generation
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitMetric(ctx context.Context, cacheName string, metrics map[string]float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	data := make([]mondriver.MetricDatum, 0, len(metrics))

	for name, value := range metrics {
		data = append(data, mondriver.MetricDatum{
			Namespace:  "Microsoft.Cache/redis",
			MetricName: name,
			Value:      value,
			Unit:       "Count", // every metric here is a Count in Azure Monitor
			Dimensions: map[string]string{"cacheName": cacheName},
			Timestamp:  now,
		})
	}

	_ = m.monitoring.PutMetricData(ctx, data)
}

// New creates a new Azure Cache mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes: writes,
		caches: memstore.New[*cacheData](counted),
		opts:   opts,
	}
}

// CreateCache creates a new Azure Cache for Redis instance.
func (m *Mock) CreateCache(ctx context.Context, cfg driver.CacheConfig) (*driver.CacheInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "cache name is required")
	}

	if err := checkClustering(&cfg); err != nil {
		return nil, err
	}

	if m.caches.Has(cfg.Name) {
		return nil, errors.Newf(errors.AlreadyExists, "cache %q already exists", cfg.Name)
	}

	engine := cfg.Engine
	if engine == "" {
		engine = "redis"
	}

	nodeType := cmp.Or(requestedNodeType(&cfg), "Standard_C1")

	endpoint := fmt.Sprintf("%s.redis.cache.windows.net:%d", cfg.Name, defaultRedisSSLPort)

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	// Apply Azure create-time defaults for fields the request omitted, so a
	// minimal create reads back the same values real Azure would return instead
	// of a null (matching the ARM RedisResource schema defaults).
	enableNonSSLPort := cfg.EnableNonSSLPort
	if enableNonSSLPort == nil {
		v := defaultEnableNonSSLPort
		enableNonSSLPort = &v
	}

	publicNetworkAccess := cfg.PublicNetworkAccess
	if publicNetworkAccess == "" {
		publicNetworkAccess = defaultPublicNetworkAccess
	}

	arn := m.cacheResourceID(&cfg.Scope, cfg.Name)

	info := driver.CacheInfo{
		Name:                cfg.Name,
		ARN:                 arn,
		Scope:               cfg.Scope,
		Location:            cmp.Or(cfg.Location, defaultLocation),
		NodeType:            nodeType,
		Engine:              engine,
		Status:              "Running",
		Endpoint:            endpoint,
		CreatedAt:           m.opts.Clock.Now().UTC().Format(time.RFC3339),
		Tags:                tags,
		SKUFamily:           cfg.SKUFamily,
		SKUCapacity:         cfg.SKUCapacity,
		ShardCount:          cfg.ShardCount,
		ReplicasPerPrimary:  cfg.ReplicasPerPrimary,
		RedisConfiguration:  cloneStringMap(cfg.RedisConfiguration),
		EnableNonSSLPort:    enableNonSSLPort,
		MinimumTLSVersion:   cfg.MinimumTLSVersion,
		PublicNetworkAccess: publicNetworkAccess,
		RedisVersion:        cmp.Or(cfg.RedisVersion, defaultRedisVersion),
		Zones:               slices.Clone(cfg.Zones),
		Identity:            azureidentity.Resolve(cfg.Identity, arn),
		PrimaryKey:          generateAccessKey(),
		SecondaryKey:        generateAccessKey(),
	}

	// Opt-in: back the cache with a real Redis, replacing the synthetic endpoint
	// with the real host:port a client connects to.
	if err := cacheengine.Provision(ctx, m.opts.CacheEngine, &info); err != nil {
		return nil, err
	}

	cd := &cacheData{
		info:  info,
		items: memstore.New[cacheItem](memstore.WithCounter(m.writes)),
	}

	m.caches.Set(cfg.Name, cd)

	result := m.withDefaults(info)

	return &result, nil
}

// requestedNodeType is the node type cfg names, itself or through its SKU:
// "Standard_C1". A SKU without a family is of family C.
func requestedNodeType(cfg *driver.CacheConfig) string {
	if cfg.NodeType != "" || cfg.SKUName == "" {
		return cfg.NodeType
	}

	return cfg.SKUName + "_" + cmp.Or(cfg.SKUFamily, "C") + strconv.Itoa(cfg.SKUCapacity)
}

// checkClustering refuses shards and replicas outside the Premium tier, the
// only one that has them.
func checkClustering(cfg *driver.CacheConfig) error {
	if cfg.ShardCount <= 0 && cfg.ReplicasPerPrimary <= 0 {
		return nil
	}

	if strings.HasPrefix(requestedNodeType(cfg), "Premium_") {
		return nil
	}

	return errors.NewReason(errors.InvalidArgument, "InvalidParameterValue", "shardCount/replicasPerPrimary require a Premium SKU")
}

// DeleteCache deletes an Azure Cache for Redis instance by name.
func (m *Mock) DeleteCache(ctx context.Context, name string) (err error) {
	at := m.scopeOf(name)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.Cache/redis", name)

	cd, ok := m.caches.Get(name)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", name)
	}

	// Tear down the real cache server backing the instance, if any.
	if err := cacheengine.Deprovision(ctx, m.opts.CacheEngine, &cd.info); err != nil {
		return err
	}

	m.caches.Delete(name)

	return nil
}

// Purge deletes every cache recorded under the resource group,
// tearing down any engine backing it. It backs the ARM resource-group delete
// cascade. An unscoped cache is never selected.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	var errs []error

	for _, name := range m.caches.Keys() {
		if cd, ok := m.caches.Get(name); ok && cd.info.Scope.InResourceGroup(in.Subscription, in.ResourceGroup) {
			if err := m.DeleteCache(ctx, name); err != nil && !errors.IsNotFound(err) {
				errs = append(errs, err)
			}
		}
	}

	return stderrors.Join(errs...)
}

// GetCache retrieves information about an Azure Cache for Redis instance.
func (m *Mock) GetCache(_ context.Context, name string) (*driver.CacheInfo, error) {
	cd, ok := m.caches.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "cache %q not found", name)
	}

	result := m.withDefaults(cd.info)

	return &result, nil
}

// withDefaults fills what a cache of an older saved state lacks, and the Redis
// settings that come with the SKU.
//
//nolint:gocritic // hugeParam: a copy of the stored record is what the caller gets
func (m *Mock) withDefaults(info driver.CacheInfo) driver.CacheInfo {
	info.Location = cmp.Or(info.Location, defaultLocation)
	info.RedisVersion = cmp.Or(info.RedisVersion, defaultRedisVersion)
	info.ARN = cmp.Or(info.ARN, m.cacheResourceID(&info.Scope, info.Name))

	redisConfig := defaultRedisConfiguration(info.NodeType)
	limit, known := redisConfig[maxClientsKey]
	maps.Copy(redisConfig, info.RedisConfiguration)

	// maxclients is read-only: a client that sends back what it read must not
	// keep the limit of an older size.
	if known {
		redisConfig[maxClientsKey] = limit
	}

	info.RedisConfiguration = redisConfig

	return info
}

// maxClientsKey is the redisConfiguration key of the client limit.
const maxClientsKey = "maxclients"

// defaultRedisConfiguration is the redisConfiguration Azure gives a cache of
// nodeType ("Standard_C1") that sets none itself. The client limits are from
// https://learn.microsoft.com/en-us/azure/azure-cache-for-redis/cache-configure,
// the reserved memory (in MB) is from the azurerm_redis_cache documentation.
func defaultRedisConfiguration(nodeType string) map[string]string {
	tier, size, _ := strings.Cut(nodeType, "_")

	reserved := "50"

	switch tier {
	case "Basic":
		reserved = "2"
	case "Premium":
		reserved = "200"
	}

	out := map[string]string{
		"maxmemory-reserved":              reserved,
		"maxfragmentationmemory-reserved": reserved,
		"maxmemory-delta":                 reserved,
	}

	maxClients := map[string]string{
		"C0": "256", "C1": "1000", "C2": "2000", "C3": "5000", "C4": "10000", "C5": "15000", "C6": "20000",
		"P1": "7500", "P2": "15000", "P3": "30000", "P4": "40000", "P5": "40000",
	}
	if n, ok := maxClients[strings.ToUpper(size)]; ok {
		out[maxClientsKey] = n
	}

	return out
}

// ListCaches lists all Azure Cache for Redis instances.
func (m *Mock) ListCaches(_ context.Context, filter scope.Scope) ([]driver.CacheInfo, error) {
	all := m.caches.SortedValues()

	caches := make([]driver.CacheInfo, 0, len(all))
	for _, cd := range all {
		if !cd.info.Scope.Matches(filter) {
			continue
		}

		info := m.withDefaults(cd.info)
		caches = append(caches, info)
	}

	return caches, nil
}

// UpdateCache replaces the mutable fields of an existing cache, using ARM
// CreateOrUpdate-on-existing semantics (node type and tags come from the
// request; identity, endpoint, and CreatedAt are preserved).
func (m *Mock) UpdateCache(_ context.Context, cfg driver.CacheConfig) (*driver.CacheInfo, error) {
	var result driver.CacheInfo

	// Mutate a copy inside the store lock, never the shared stored pointer:
	// GetCache snapshots cd.info without a lock, and a Get-then-Set would lose
	// a concurrent child write. The items store pointer is preserved (data
	// plane survives the update).
	ok := m.caches.Update(cfg.Name, func(cd *cacheData) *cacheData {
		updated := *cd
		m.applyCacheConfig(&updated.info, &cfg)
		result = m.withDefaults(updated.info)

		return &updated
	})
	if !ok {
		return nil, errors.Newf(errors.NotFound, "cache %q not found", cfg.Name)
	}

	return &result, nil
}

// cloneCacheInfo copies the mutable fields of info, so a caller that edits what
// it is given back cannot change the stored cache without a counted write.
func cloneCacheInfo(info *driver.CacheInfo) driver.CacheInfo {
	out := *info
	out.Tags = maps.Clone(info.Tags)
	out.Zones = slices.Clone(info.Zones)
	out.RedisConfiguration = cloneStringMap(info.RedisConfiguration)

	if info.EnableNonSSLPort != nil {
		v := *info.EnableNonSSLPort
		out.EnableNonSSLPort = &v
	}

	return out
}

// replaceCacheConfig writes every mutable field of info from cfg, so a setting
// the request omits returns to its create-time default rather than keeping the
// stored value. That is the whole difference between a PUT and a PATCH here. An
// omitted identity is the exception: like real Azure, a PUT without one leaves
// the stored managed identity in place rather than removing it.
func (m *Mock) replaceCacheConfig(info *driver.CacheInfo, cfg *driver.CacheConfig) {
	info.NodeType = cmp.Or(requestedNodeType(cfg), "Standard_C1")
	info.SKUFamily = cfg.SKUFamily
	info.SKUCapacity = cfg.SKUCapacity
	info.ShardCount = cfg.ShardCount
	info.ReplicasPerPrimary = cfg.ReplicasPerPrimary

	info.RedisConfiguration = cloneStringMap(cfg.RedisConfiguration)

	nonSSL := defaultEnableNonSSLPort
	if cfg.EnableNonSSLPort != nil {
		nonSSL = *cfg.EnableNonSSLPort
	}

	info.EnableNonSSLPort = &nonSSL

	info.MinimumTLSVersion = cfg.MinimumTLSVersion
	info.PublicNetworkAccess = cmp.Or(cfg.PublicNetworkAccess, defaultPublicNetworkAccess)
	info.RedisVersion = cmp.Or(cfg.RedisVersion, defaultRedisVersion)
	info.Zones = slices.Clone(cfg.Zones)
	info.Tags = maps.Clone(cfg.Tags)

	if cfg.Identity != nil {
		info.Identity = m.resolveIdentity(info, cfg.Identity)
	}

	if !cfg.Scope.IsZero() {
		info.Scope = cfg.Scope
		info.ARN = m.cacheResourceID(&info.Scope, info.Name)
	}
}

// Access key names accepted by RegenerateCacheKey.
const (
	keyPrimary   = "Primary"
	keySecondary = "Secondary"
)

// cacheResourceID is the ARM id of the cache name in scope s, falling back to
// the mock's default subscription and resource group when s omits them.
func (m *Mock) cacheResourceID(s *scope.Scope, name string) string {
	sub := cmp.Or(s.Subscription, m.opts.AccountID)
	rg := cmp.Or(s.ResourceGroup, defaultResourceGroup)

	return idgen.AzureID(sub, rg, "Microsoft.Cache", "redis", name)
}

// resolveIdentity resolves a new identity for a stored cache. A system-assigned
// principal stays the same while the identity stays enabled.
func (m *Mock) resolveIdentity(info *driver.CacheInfo, requested *azureidentity.Identity) *azureidentity.Identity {
	out := azureidentity.Resolve(requested, m.cacheResourceID(&info.Scope, info.Name))

	if old := info.Identity; out != nil && out.PrincipalID != "" && old != nil && old.PrincipalID != "" {
		out.PrincipalID, out.TenantID = old.PrincipalID, old.TenantID
	}

	return out
}

// applyCacheConfig applies the supplied mutable fields of cfg to info.
func (m *Mock) applyCacheConfig(info *driver.CacheInfo, cfg *driver.CacheConfig) {
	applyCacheSizing(info, cfg)
	m.applyCacheSettings(info, cfg)
}

// applyCacheSizing applies the node type, SKU and clustering fields.
func applyCacheSizing(info *driver.CacheInfo, cfg *driver.CacheConfig) {
	info.NodeType = cmp.Or(requestedNodeType(cfg), info.NodeType)

	// The ARM SKU is atomic: a request carries name+family+capacity together. A
	// wire update records the family whenever it supplies a SKU, so treat family
	// presence as "a SKU was supplied" and apply the capacity alongside it,
	// including capacity 0, so a scale down to the Basic/Standard C0 tier is not
	// silently dropped. A family-less update (no SKU supplied) leaves both fields
	// unchanged.
	if cfg.SKUFamily != "" {
		info.SKUFamily = cfg.SKUFamily
		info.SKUCapacity = cfg.SKUCapacity
	}

	if cfg.ShardCount > 0 {
		info.ShardCount = cfg.ShardCount
	}

	if cfg.ReplicasPerPrimary > 0 {
		info.ReplicasPerPrimary = cfg.ReplicasPerPrimary
	}
}

// applyCacheSettings applies the Redis settings, tags and scope.
func (m *Mock) applyCacheSettings(info *driver.CacheInfo, cfg *driver.CacheConfig) {
	// Nil/empty means "not supplied" on a partial update: a tags-only or
	// scale-only PATCH must not wipe redisConfiguration/enableNonSslPort/etc.
	if cfg.RedisConfiguration != nil {
		info.RedisConfiguration = cloneStringMap(cfg.RedisConfiguration)
	}

	if cfg.EnableNonSSLPort != nil {
		info.EnableNonSSLPort = cfg.EnableNonSSLPort
	}

	if cfg.MinimumTLSVersion != "" {
		info.MinimumTLSVersion = cfg.MinimumTLSVersion
	}

	if cfg.Zones != nil {
		info.Zones = slices.Clone(cfg.Zones)
	}

	if cfg.Identity != nil {
		info.Identity = m.resolveIdentity(info, cfg.Identity)
	}

	if cfg.PublicNetworkAccess != "" {
		info.PublicNetworkAccess = cfg.PublicNetworkAccess
	}

	if cfg.RedisVersion != "" {
		info.RedisVersion = cfg.RedisVersion
	}

	if cfg.Tags != nil {
		info.Tags = maps.Clone(cfg.Tags)
	}

	if !cfg.Scope.IsZero() {
		info.Scope = cfg.Scope
		info.ARN = m.cacheResourceID(&info.Scope, info.Name)
	}
}

// ListCacheKeys returns the cache's current primary and secondary access keys.
func (m *Mock) ListCacheKeys(_ context.Context, name string) (primary, secondary string, err error) {
	cd, ok := m.caches.Get(name)
	if !ok {
		return "", "", errors.Newf(errors.NotFound, "cache %q not found", name)
	}

	return cd.info.PrimaryKey, cd.info.SecondaryKey, nil
}

func checkKeyType(keyType string) error {
	if keyType == keyPrimary || keyType == keySecondary {
		return nil
	}

	return errors.NewReason(errors.InvalidArgument, "InvalidParameterValue", "keyType must be Primary or Secondary")
}

// RegenerateCacheKey rotates the requested key ("Primary" or "Secondary") and
// returns both current keys.
func (m *Mock) RegenerateCacheKey(_ context.Context, name, keyType string) (primary, secondary string, err error) {
	if err := checkKeyType(keyType); err != nil {
		return "", "", err
	}

	// Mutate a copy and swap it in under the store lock, never the shared
	// stored pointer: GetCache snapshots cd.info without a lock, and a
	// Get-then-Set would drop a concurrent child write.
	ok := m.caches.Update(name, func(cd *cacheData) *cacheData {
		updated := *cd

		if keyType == keySecondary {
			updated.info.SecondaryKey = generateAccessKey()
		} else {
			updated.info.PrimaryKey = generateAccessKey()
		}

		primary, secondary = updated.info.PrimaryKey, updated.info.SecondaryKey

		return &updated
	})
	if !ok {
		return "", "", errors.Newf(errors.NotFound, "cache %q not found", name)
	}

	return primary, secondary, nil
}

// cloneStringMap returns a copy of m, or nil when m is nil, so stored cache
// state never aliases the caller's map.
func cloneStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}

	return maps.Clone(m)
}

// generateAccessKey returns a fresh 44-character base64 Redis access key,
// matching the shape of a real Azure Cache for Redis key.
func generateAccessKey() string {
	b := make([]byte, accessKeyBytes)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand.Read never returns an error on supported platforms; fall
		// back to a deterministic value rather than panicking.
		return base64.StdEncoding.EncodeToString(make([]byte, accessKeyBytes))
	}

	return base64.StdEncoding.EncodeToString(b)
}

// Set stores a value in the cache with an optional TTL.
func (m *Mock) Set(ctx context.Context, cacheName, key string, value []byte, ttl time.Duration) error {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	data := make([]byte, len(value))
	copy(data, value)

	item := cacheItem{Value: data}

	if ttl > 0 {
		item.ExpiresAt = m.opts.Clock.Now().Add(ttl)
		item.HasTTL = true
	}

	cd.items.Set(key, item)

	m.emitMetric(ctx, cacheName, map[string]float64{"SetCommands": 1, metricCommandsProcessed: 1})

	return nil
}

// Get retrieves a value from the cache.
func (m *Mock) Get(ctx context.Context, cacheName, key string) (*driver.Item, error) {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	item, ok := cd.items.Get(key)
	if !ok {
		m.emitMetric(ctx, cacheName, map[string]float64{
			metricCacheMisses: 1, metricGetCommands: 1, metricCommandsProcessed: 1,
		})

		return nil, errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	now := m.opts.Clock.Now()
	if item.HasTTL && now.After(item.ExpiresAt) {
		cd.items.Delete(key)

		m.emitMetric(ctx, cacheName, map[string]float64{
			metricCacheMisses: 1, metricGetCommands: 1, metricCommandsProcessed: 1,
		})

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

	m.emitMetric(ctx, cacheName, map[string]float64{
		"CacheHits": 1, metricGetCommands: 1, metricCommandsProcessed: 1,
	})

	return result, nil
}

// Delete removes a value from the cache.
func (m *Mock) Delete(ctx context.Context, cacheName, key string) error {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	if !cd.items.Delete(key) {
		return errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	m.emitMetric(ctx, cacheName, map[string]float64{metricCommandsProcessed: 1})

	return nil
}

// Keys returns all keys matching the given pattern in the cache.
func (m *Mock) Keys(_ context.Context, cacheName, pattern string) ([]string, error) {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "cache %q not found", cacheName)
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
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	cd.items.Clear()

	return nil
}

// Expire sets a TTL on an existing key.
func (m *Mock) Expire(_ context.Context, cacheName, key string, ttl time.Duration) error {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", cacheName)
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
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return 0, errors.Newf(errors.NotFound, "cache %q not found", cacheName)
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
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", cacheName)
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
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return 0, errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	newVal, err := applyDelta(cd, key, delta, m.opts.Clock.Now())
	if err != nil {
		return 0, err
	}

	m.emitMetric(ctx, cacheName, map[string]float64{metricCommandsProcessed: 1})

	return newVal, nil
}

// Decr atomically decrements the integer value of a key by 1.
func (m *Mock) Decr(ctx context.Context, cacheName, key string) (int64, error) {
	return m.DecrBy(ctx, cacheName, key, 1)
}

// DecrBy atomically decrements the integer value of a key by delta.
func (m *Mock) DecrBy(ctx context.Context, cacheName, key string, delta int64) (int64, error) {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return 0, errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	newVal, err := applyDelta(cd, key, -delta, m.opts.Clock.Now())
	if err != nil {
		return 0, err
	}

	m.emitMetric(ctx, cacheName, map[string]float64{metricCommandsProcessed: 1})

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
