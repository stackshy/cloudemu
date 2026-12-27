package memorystore

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// Tags older snapshots kept the instance settings in, before the backend
// stored them.
const (
	legacyVersionTag      = "cloudemu:gcpRedisVersion"
	legacyMemoryTag       = "cloudemu:gcpMemorySizeGb"
	legacyReplicaCountTag = "cloudemu:gcpReplicaCount"
	legacyReadReplicasTag = "cloudemu:gcpReadReplicasMode"
	legacyConfigsTag      = "cloudemu:gcpRedisConfigs"
	legacyAuthTag         = "cloudemu:gcpAuthEnabled"

	legacyReservedRangeTag     = "cloudemu:gcpReservedIpRange"
	legacyNetworkTag           = "cloudemu:gcpAuthorizedNetwork"
	legacyConnectModeTag       = "cloudemu:gcpConnectMode"
	legacyTransitEncryptionTag = "cloudemu:gcpTransitEncryptionMode"
)

// locationTag is the reserved tag the wire layer records an instance's region in.
const locationTag = "cloudemu:gcpLocation"

// migrateKey is the store key of an instance from a snapshot. Older snapshots
// keyed every instance by its short id; one that records its project and
// location moves to its full resource name.
func migrateKey(key string, info *driver.CacheInfo) string {
	project, location := info.Scope.Project, info.Tags[locationTag]
	if _, _, _, full := splitName(key); full || project == "" || location == "" {
		return key
	}

	info.Name = resourceName(project, location, key)

	return info.Name
}

// migrateLegacy moves an instance from an older snapshot onto the fields the
// backend checks today, keeping what the instance reported. Settings the old
// build accepted but the API does not, such as two replicas without read
// replicas, are kept as they are: updates only check the fields they change.
func migrateLegacy(info *driver.CacheInfo) {
	// Older snapshots stored a capacity tier such as "M1" as the node type.
	if validateTier(info.NodeType) != nil {
		info.NodeType = tierBasic
	}

	if info.Engine != engineRedis || info.Redis != nil {
		return
	}

	tags := info.Tags

	if info.EngineVersion == "" {
		info.EngineVersion = legacyRedisVersion
		if v := tags[legacyVersionTag]; v != "" {
			info.EngineVersion = v
		}
	}

	info.Redis = legacySpec(info.NodeType, tags)

	if on, _ := strconv.ParseBool(tags[legacyAuthTag]); on && !info.AuthTokenEnabled {
		info.AuthTokenEnabled = true
		info.PrimaryKey = idgen.UUID()
	}

	for _, k := range []string{
		legacyVersionTag, legacyMemoryTag, legacyReplicaCountTag, legacyReadReplicasTag, legacyConfigsTag, legacyAuthTag,
	} {
		delete(tags, k)
	}
}

// migrateSettings moves the settings older snapshots kept in tags into the
// spec, and completes an instance with in-transit encryption that was saved
// before it had a certificate authority.
func migrateSettings(info *driver.CacheInfo, now time.Time) error {
	if info.Redis == nil {
		return nil
	}

	move := func(tag string, field *string) {
		if v, ok := info.Tags[tag]; ok {
			*field = v

			delete(info.Tags, tag)
		}
	}

	move(legacyReservedRangeTag, &info.Redis.ReservedIPRange)
	move(legacyNetworkTag, &info.Redis.AuthorizedNetwork)
	move(legacyConnectModeTag, &info.Redis.ConnectMode)
	move(legacyTransitEncryptionTag, &info.Redis.TransitEncryptionMode)

	if !servesTLS(info.Redis) || len(info.ServerCACerts) > 0 {
		return nil
	}

	if host, ok := strings.CutSuffix(info.Endpoint, ":"+strconv.Itoa(defaultRedisPort)); ok {
		info.Endpoint = host + ":" + strconv.Itoa(tlsRedisPort)
	}

	certs, err := serverCACerts(info.Redis, now)
	info.ServerCACerts = certs

	return err
}

func legacySpec(tier string, tags map[string]string) *driver.RedisSpec {
	spec := &driver.RedisSpec{
		MemorySizeGB:     legacyMemory(tags[legacyMemoryTag]),
		ReadReplicasMode: readReplicasDisabled,
		Persistence:      &driver.RedisPersistence{Mode: persistenceDisabled},
	}

	if tags[legacyReadReplicasTag] == readReplicasEnabled {
		spec.ReadReplicasMode = readReplicasEnabled
	}

	count, err := strconv.Atoi(tags[legacyReplicaCountTag])
	if err != nil || count <= 0 {
		count, _, _ = replicaRange(tier, spec.ReadReplicasMode)
	}

	spec.ReplicaCount = count

	if raw := tags[legacyConfigsTag]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &spec.RedisConfigs)
	}

	return spec
}

func legacyMemory(raw string) int {
	n, err := strconv.Atoi(raw)
	if err != nil || n < minMemoryGB {
		return minMemoryGB
	}

	return n
}
