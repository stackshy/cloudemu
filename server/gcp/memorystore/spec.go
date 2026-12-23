package memorystore

import (
	"maps"
	"slices"
	"strconv"

	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// nodeJSON mirrors redis/v1 NodeInfo.
type nodeJSON struct {
	ID   string `json:"id"`
	Zone string `json:"zone"`
}

// updatableField reports whether instances.patch can change a field. The rest
// are immutable or changed through a custom method.
func updatableField(field string) bool {
	switch field {
	case "displayName", "labels", "memorySizeGb", "redisConfigs", "replicaCount",
		"authEnabled", policyField, "readReplicasMode":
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
		if !updatableField(f) {
			return "field " + f + " in updateMask cannot be updated"
		}
	}

	return ""
}

// storedSpec is the instance's sizing. Older snapshots kept it in tags.
func storedSpec(info *cachedriver.CacheInfo) cachedriver.RedisSpec {
	if info.Redis != nil {
		spec := *info.Redis
		spec.RedisConfigs = maps.Clone(info.Redis.RedisConfigs)

		return spec
	}

	size := int64(defaultMemorySizeGb)
	if v, err := strconv.ParseInt(info.Tags[memorySizeTag], 10, 64); err == nil && v > 0 {
		size = v
	}

	return cachedriver.RedisSpec{
		MemorySizeGB:     int(size),
		ReplicaCount:     int(intFromTag(info.Tags[replicaCountTag])),
		ReadReplicasMode: info.Tags[readReplicasModeTag],
		RedisConfigs:     redisConfigsFromTags(info.Tags),
	}
}

func createSpec(body *instanceJSON) *cachedriver.RedisSpec {
	return &cachedriver.RedisSpec{
		MemorySizeGB:     int(body.MemorySizeGb),
		ReplicaCount:     int(body.ReplicaCount),
		ReadReplicasMode: body.ReadReplicasMode,
		RedisConfigs:     maps.Clone(body.RedisConfigs),
	}
}

// patchedSpec is the whole sizing a PATCH asks for, nil when it changes none of
// it. An explicit mask applies the body value even when zero; without a mask
// only values the body sets apply.
func patchedSpec(body *instanceJSON, existing *cachedriver.CacheInfo, mask fieldMask) *cachedriver.RedisSpec {
	spec := storedSpec(existing)
	touched := existing.Redis == nil // move a legacy instance off its tags

	if mask.explicit("memorySizeGb") || (mask == nil && body.MemorySizeGb > 0) {
		spec.MemorySizeGB, touched = int(body.MemorySizeGb), true
	}

	if mask.explicit("replicaCount") || (mask == nil && body.ReplicaCount > 0) {
		spec.ReplicaCount, touched = int(body.ReplicaCount), true
	}

	if mask.explicit("readReplicasMode") || (mask == nil && body.ReadReplicasMode != "") {
		spec.ReadReplicasMode, touched = body.ReadReplicasMode, true
	}

	switch mask.mapMode("redisConfigs") {
	case mapModeReplace:
		spec.RedisConfigs, touched = maps.Clone(body.RedisConfigs), true
	case mapModeMerge:
		if len(body.RedisConfigs) > 0 {
			if spec.RedisConfigs == nil {
				spec.RedisConfigs = make(map[string]string, len(body.RedisConfigs))
			}

			maps.Copy(spec.RedisConfigs, body.RedisConfigs)

			touched = true
		}
	case mapModePreserve:
	}

	if !touched {
		return nil
	}

	return &spec
}

// dropLegacySpecTags removes the tags older snapshots used for the sizing the
// backend now stores.
func dropLegacySpecTags(tags map[string]string) {
	for _, k := range []string{memorySizeTag, replicaCountTag, readReplicasModeTag, redisConfigsTag} {
		delete(tags, k)
	}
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
