package cache

import (
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	redisResourceType = "Microsoft.Cache/redis"
	defaultLocation   = "eastus"
	// provisioningStateSucceeded is the terminal LRO state; the mock applies
	// mutations synchronously so every response is already Succeeded, which
	// terminates the SDK's poller on the first response.
	provisioningStateSucceeded = "Succeeded"
	defaultRedisSSLPort        = 6380
	defaultRedisPort           = 6379
	defaultRedisVersion        = "6.0"
)

// skuJSON mirrors the armredis SKU. Name is the tier (Basic/Standard/Premium),
// Family is C (Basic/Standard) or P (Premium), and Capacity is the size unit;
// all recorded on the driver so the SDK round-trips the exact SKU it sent.
type skuJSON struct {
	Name   string `json:"name,omitempty"`
	Family string `json:"family,omitempty"`
	// Capacity has no omitempty: real Azure always returns the SKU capacity, and
	// capacity 0 is the valid Basic/Standard C0 tier (the cheapest, and the
	// default in many azurerm_redis_cache configs). Omitting a 0 would make a C0
	// cache read back without a capacity, which azurerm reads as a drift source.
	Capacity int `json:"capacity"`
}

// redisProperties mirrors the subset of armredis Properties the cache driver
// can populate. ShardCount and ReplicasPerPrimary describe a Premium clustered
// cache; both are omitted when unset (a non-clustered cache).
type redisProperties struct {
	ProvisioningState  string   `json:"provisioningState,omitempty"`
	RedisVersion       string   `json:"redisVersion,omitempty"`
	SKU                *skuJSON `json:"sku,omitempty"`
	HostName           string   `json:"hostName,omitempty"`
	SSLPort            int      `json:"sslPort,omitempty"`
	Port               int      `json:"port,omitempty"`
	ShardCount         int      `json:"shardCount,omitempty"`
	ReplicasPerPrimary int      `json:"replicasPerPrimary,omitempty"`
	// ReplicasPerMaster is the legacy alias for ReplicasPerPrimary. It is
	// accepted on input (older SDKs still send it) but not emitted: the
	// response carries the current replicasPerPrimary field.
	ReplicasPerMaster int `json:"replicasPerMaster,omitempty"`

	// RedisConfiguration is the arbitrary Redis settings map (maxmemory-policy,
	// maxmemory-reserved, and unmodeled passthrough keys). Decoded from the
	// request and echoed back verbatim so IaC converges.
	RedisConfiguration map[string]string `json:"redisConfiguration,omitempty"`

	// EnableNonSSLPort is the enableNonSslPort flag; a pointer so an unset value
	// is omitted rather than emitted as a spurious false.
	EnableNonSSLPort *bool `json:"enableNonSslPort,omitempty"`

	// MinimumTLSVersion and PublicNetworkAccess mirror the armredis fields of the
	// same name and round-trip whatever the request supplied.
	MinimumTLSVersion   string `json:"minimumTlsVersion,omitempty"`
	PublicNetworkAccess string `json:"publicNetworkAccess,omitempty"`

	// AccessKeys carries the cache's access keys. Real Azure populates it only
	// on the Create/Update response (never on Get/List), so it is set by the
	// create-or-update handler and omitted elsewhere.
	AccessKeys *accessKeysJSON `json:"accessKeys,omitempty"`
}

// accessKeysJSON mirrors the armredis RedisAccessKeys / AccessKeys shape
// returned by listKeys, regenerateKey, and the create/update response.
type accessKeysJSON struct {
	PrimaryKey   string `json:"primaryKey,omitempty"`
	SecondaryKey string `json:"secondaryKey,omitempty"`
}

// redisJSON mirrors the armredis ResourceInfo / CreateParameters resource.
type redisJSON struct {
	ID         string                  `json:"id,omitempty"`
	Name       string                  `json:"name,omitempty"`
	Type       string                  `json:"type,omitempty"`
	Location   string                  `json:"location,omitempty"`
	Tags       map[string]string       `json:"tags,omitempty"`
	Zones      []string                `json:"zones,omitempty"`
	Identity   *azureidentity.Identity `json:"identity,omitempty"`
	Properties *redisProperties        `json:"properties,omitempty"`
}

type redisListResult struct {
	Value []redisJSON `json:"value"`
}

// regenerateKeyRequest is the RegenerateKey request body: keyType selects which
// access key to rotate ("Primary" or "Secondary").
type regenerateKeyRequest struct {
	KeyType string `json:"keyType"`
}

// skuNameFromNodeType extracts the SKU tier (Basic/Standard/Premium) from the
// driver's node-type string. Azure node types look like "Standard_C1", so the
// tier is the segment before the underscore. Falls back to "Standard".
func skuNameFromNodeType(nodeType string) string {
	if i := strings.Index(nodeType, "_"); i > 0 {
		return nodeType[:i]
	}

	if nodeType != "" {
		return nodeType
	}

	return "Standard"
}

// hostAndSSLPort splits the driver's "host:port" endpoint. Azure Redis exposes
// an SSL port (default 6380); the port suffix, when present, is used.
func hostAndSSLPort(endpoint string) (string, int) {
	if endpoint == "" {
		return "", defaultRedisSSLPort
	}

	host := endpoint
	port := defaultRedisSSLPort

	if i := strings.LastIndex(endpoint, ":"); i >= 0 {
		host = endpoint[:i]
		if p, err := strconv.Atoi(endpoint[i+1:]); err == nil {
			port = p
		}
	}

	return host, port
}

// toRedisJSON converts a driver CacheInfo into its ARM element. The id carries
// the scope the cache was created in; resources without a recorded scope
// (portable-API creations) fall back to the request path's scope.
func toRedisJSON(rp *azurearm.ResourcePath, info *cachedriver.CacheInfo) redisJSON {
	host, sslPort := hostAndSSLPort(info.Endpoint)

	sub := info.Scope.Subscription
	if sub == "" {
		sub = rp.Subscription
	}

	rg := info.Scope.ResourceGroup
	if rg == "" {
		rg = rp.ResourceGroup
	}

	// Return the region the cache was created in; fall back to the default only
	// for records that carry no location (e.g. portable-API creations).
	location := info.Location
	if location == "" {
		location = defaultLocation
	}

	redisVersion := info.RedisVersion
	if redisVersion == "" {
		redisVersion = defaultRedisVersion
	}

	return redisJSON{
		ID:       azurearm.BuildResourceID(sub, rg, providerName, typeRedis, info.Name),
		Name:     info.Name,
		Type:     redisResourceType,
		Location: location,
		Tags:     info.Tags,
		Zones:    info.Zones,
		Identity: info.Identity,
		Properties: &redisProperties{
			ProvisioningState:   provisioningStateSucceeded,
			RedisVersion:        redisVersion,
			SKU:                 skuFromInfo(info),
			HostName:            host,
			Port:                defaultRedisPort,
			SSLPort:             sslPort,
			ShardCount:          info.ShardCount,
			ReplicasPerPrimary:  info.ReplicasPerPrimary,
			RedisConfiguration:  info.RedisConfiguration,
			EnableNonSSLPort:    info.EnableNonSSLPort,
			MinimumTLSVersion:   info.MinimumTLSVersion,
			PublicNetworkAccess: info.PublicNetworkAccess,
		},
	}
}

// skuFromInfo builds the ARM SKU from the recorded driver fields. A wire
// create/update records the SKU family the request supplied, so when a family
// is present the recorded capacity is authoritative and round-trips verbatim,
// including capacity 0, the Basic/Standard C0 tier. Only a cache created
// through the portable API records no SKU family; that case falls back to a
// plausible C1 SKU so its Get still returns a well-formed sku.
func skuFromInfo(info *cachedriver.CacheInfo) *skuJSON {
	if info.SKUFamily != "" {
		return &skuJSON{
			Name:     skuNameFromNodeType(info.NodeType),
			Family:   info.SKUFamily,
			Capacity: info.SKUCapacity,
		}
	}

	return &skuJSON{
		Name:     skuNameFromNodeType(info.NodeType),
		Family:   "C",
		Capacity: 1,
	}
}
