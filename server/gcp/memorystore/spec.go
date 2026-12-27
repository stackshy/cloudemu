package memorystore

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	engineRedis             = "redis"
	fieldDisplayName        = "displayName"
	fieldReadReplicasMode   = "readReplicasMode"
	fieldRedisConfigs       = "redisConfigs"
	fieldSecondaryIPRange   = "secondaryIpRange"
	fieldMaintenanceVersion = "maintenanceVersion"
	persistenceField        = "persistenceConfig"
)

// persistenceJSON mirrors redis/v1 PersistenceConfig.
type persistenceJSON struct {
	PersistenceMode      string `json:"persistenceMode,omitempty"`
	RdbSnapshotPeriod    string `json:"rdbSnapshotPeriod,omitempty"`
	RdbSnapshotStartTime string `json:"rdbSnapshotStartTime,omitempty"`
}

func fromPersistenceJSON(in *persistenceJSON) *cachedriver.RedisPersistence {
	if in == nil {
		return nil
	}

	return &cachedriver.RedisPersistence{
		Mode: in.PersistenceMode, SnapshotPeriod: in.RdbSnapshotPeriod, SnapshotStartTime: in.RdbSnapshotStartTime,
	}
}

func toPersistenceJSON(in *cachedriver.RedisPersistence) *persistenceJSON {
	if in == nil {
		return nil
	}

	return &persistenceJSON{
		PersistenceMode: in.Mode, RdbSnapshotPeriod: in.SnapshotPeriod, RdbSnapshotStartTime: in.SnapshotStartTime,
	}
}

// nodeJSON mirrors redis/v1 NodeInfo.
type nodeJSON struct {
	ID   string `json:"id"`
	Zone string `json:"zone"`
}

// updatableField reports whether instances.patch can change a field. The rest
// are immutable or changed through a custom method.
func updatableField(field string) bool {
	switch field {
	case fieldDisplayName, "labels", "memorySizeGb", fieldRedisConfigs, "replicaCount",
		"authEnabled", policyField, fieldReadReplicasMode, fieldSecondaryIPRange, persistenceField,
		fieldMaintenanceVersion:
		return true
	}

	return false
}

// checkUpdateMask reports why a mask cannot be applied, empty when it can.
func checkUpdateMask(mask fieldMask) string {
	if mask.explicit("redisVersion") {
		return "redisVersion cannot be changed with patch; use the upgrade method"
	}

	for _, f := range slices.Sorted(maps.Keys(mask)) {
		if sub, ok := strings.CutPrefix(f, persistenceField+"."); ok {
			if persistenceSubfield(sub) {
				continue
			}
		}

		if !updatableField(f) {
			return "field " + f + " in updateMask cannot be updated"
		}
	}

	return ""
}

// storedSpec is the instance's sizing.
func storedSpec(info *cachedriver.CacheInfo) cachedriver.RedisSpec {
	if info.Redis == nil {
		return cachedriver.RedisSpec{MemorySizeGB: defaultMemorySizeGb}
	}

	spec := *info.Redis
	spec.RedisConfigs = maps.Clone(info.Redis.RedisConfigs)

	return spec
}

func createSpec(body *instanceJSON) *cachedriver.RedisSpec {
	return &cachedriver.RedisSpec{
		MemorySizeGB:     int(body.MemorySizeGb),
		ReplicaCount:     int(body.ReplicaCount),
		ReadReplicasMode: body.ReadReplicasMode,
		RedisConfigs:     maps.Clone(body.RedisConfigs),
		SecondaryIPRange: body.SecondaryIPRange,
		Persistence:      fromPersistenceJSON(body.PersistenceConfig),

		ReservedIPRange:       body.ReservedIPRng,
		AuthorizedNetwork:     body.AuthorizedNetwork,
		ConnectMode:           body.ConnectMode,
		TransitEncryptionMode: body.TransitEncryption,
	}
}

// patchedSpec is the whole sizing a PATCH asks for, nil when it changes none of
// it. An explicit mask applies the body value even when zero; without a mask
// only values the body sets apply.
func patchedSpec(body *instanceJSON, existing *cachedriver.CacheInfo, mask fieldMask) *cachedriver.RedisSpec {
	spec := storedSpec(existing)

	scalars := patchScalars(&spec, body, mask)
	configs := patchRedisConfigs(&spec, body.RedisConfigs, mask.mapMode(fieldRedisConfigs))
	extras := patchExtras(&spec, body, mask)

	if !scalars && !configs && !extras {
		return nil
	}

	return &spec
}

// patchScalars folds memorySizeGb, replicaCount and readReplicasMode in and
// reports whether any applied.
func patchScalars(spec *cachedriver.RedisSpec, body *instanceJSON, mask fieldMask) bool {
	touched := false

	if mask.explicit("memorySizeGb") || (mask == nil && body.MemorySizeGb > 0) {
		spec.MemorySizeGB, touched = int(body.MemorySizeGb), true
	}

	if mask.explicit("replicaCount") || (mask == nil && body.ReplicaCount > 0) {
		spec.ReplicaCount, touched = int(body.ReplicaCount), true
	}

	if mask.explicit(fieldReadReplicasMode) || (mask == nil && body.ReadReplicasMode != "") {
		spec.ReadReplicasMode, touched = body.ReadReplicasMode, true
	}

	return touched
}

// patchExtras folds secondaryIpRange and persistenceConfig in and reports
// whether either applied.
func patchExtras(spec *cachedriver.RedisSpec, body *instanceJSON, mask fieldMask) bool {
	touched := false

	if mask.explicit(fieldSecondaryIPRange) || (mask == nil && body.SecondaryIPRange != "") {
		spec.SecondaryIPRange, touched = body.SecondaryIPRange, true
	}

	if mask.explicit(persistenceField) || (mask == nil && body.PersistenceConfig != nil) {
		spec.Persistence, touched = patchedPersistence(spec.Persistence, body.PersistenceConfig, mask), true
	}

	return touched
}

func persistenceSubfield(name string) bool {
	switch name {
	case "persistenceMode", "rdbSnapshotPeriod", "rdbSnapshotStartTime":
		return true
	}

	return false
}

// patchedPersistence is the persistence config a PATCH asks for. A mask that
// names subfields changes only those and keeps the rest of the stored config;
// otherwise the body replaces it.
func patchedPersistence(stored *cachedriver.RedisPersistence, body *persistenceJSON, mask fieldMask) *cachedriver.RedisPersistence {
	if body == nil {
		body = &persistenceJSON{}
	}

	out := cachedriver.RedisPersistence{}
	if stored != nil {
		out = *stored
	}

	sub := func(name string) bool { return mask.explicit(persistenceField + "." + name) }

	if !sub("persistenceMode") && !sub("rdbSnapshotPeriod") && !sub("rdbSnapshotStartTime") {
		return fromPersistenceJSON(body)
	}

	if sub("persistenceMode") {
		out.Mode = body.PersistenceMode
	}

	if sub("rdbSnapshotPeriod") {
		out.SnapshotPeriod = body.RdbSnapshotPeriod
	}

	if sub("rdbSnapshotStartTime") {
		out.SnapshotStartTime = body.RdbSnapshotStartTime
	}

	return &out
}

// patchRedisConfigs folds the request configs in: replace swaps the whole map,
// merge overlays the entries the request sets. It reports whether it changed
// anything.
func patchRedisConfigs(spec *cachedriver.RedisSpec, cfg map[string]string, mode mapFieldMode) bool {
	switch mode {
	case mapModeReplace:
		spec.RedisConfigs = maps.Clone(cfg)

		return true
	case mapModeMerge:
		if len(cfg) == 0 {
			return false
		}

		if spec.RedisConfigs == nil {
			spec.RedisConfigs = make(map[string]string, len(cfg))
		}

		maps.Copy(spec.RedisConfigs, cfg)

		return true
	case mapModePreserve:
	}

	return false
}

// alternativeZone is the standby zone of a STANDARD_HA instance: the requested
// one, or another zone of the region.
func alternativeZone(region, zone, tier string, tags map[string]string) string {
	if tier != tierStandardHA {
		return tags[alternativeZoneTag]
	}

	if alt := tags[alternativeZoneTag]; alt != "" {
		return alt
	}

	if alt := region + "-b"; alt != zone {
		return alt
	}

	return region + defaultZoneSuffix
}

// instanceNodes lists the primary and its replicas, the primary in the zone
// that currently serves it.
func instanceNodes(primary, standby string, replicas int) []nodeJSON {
	nodes := []nodeJSON{{ID: "node-0", Zone: primary}}

	for i := 1; i <= replicas; i++ {
		zone := standby
		if zone == "" {
			zone = primary
		}

		nodes = append(nodes, nodeJSON{ID: "node-" + strconv.Itoa(i), Zone: zone})
	}

	return nodes
}
