package memorystore

import (
	"maps"
	"slices"
	"strconv"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// configKind says what values a redisConfigs key takes.
type configKind int

const (
	configText configKind = iota
	configYesNo
	configCount    // a non-negative integer
	configPositive // an integer above zero
	configPolicy   // a maxmemory-policy name
	configMemoryGB // a number no larger than memorySizeGb
)

// redisConfigRule is the first Redis version that accepts a key, empty for all
// of them, and the values it takes.
type redisConfigRule struct {
	since string
	kind  configKind
}

const (
	maxDatabases = 100
	keyDatabases = "databases"
)

// redisConfigRules lists the modifiable redisConfigs keys.
//
//nolint:gochecknoglobals // immutable lookup table
var redisConfigRules = map[string]redisConfigRule{
	"maxmemory-gb":             {redis40, configMemoryGB},
	"maxmemory-policy":         {"", configPolicy},
	"notify-keyspace-events":   {"", configText},
	"timeout":                  {"", configCount},
	keyDatabases:               {"", configPositive},
	"activedefrag":             {redis40, configYesNo},
	"lfu-decay-time":           {redis40, configCount},
	"lfu-log-factor":           {redis40, configCount},
	"stream-node-max-bytes":    {redis50, configPositive},
	"stream-node-max-entries":  {redis50, configPositive},
	"lazyfree-lazy-eviction":   {redis70, configYesNo},
	"lazyfree-lazy-expire":     {redis70, configYesNo},
	"lazyfree-lazy-user-del":   {redis70, configYesNo},
	"lazyfree-lazy-user-flush": {redis70, configYesNo},
	"maxmemory-clients":        {redis70, configText},
}

// checkRedisConfigs checks the keys a request adds or changes. databases can
// only be set at create.
func checkRedisConfigs(spec, old *driver.RedisSpec, version string) error {
	var before map[string]string
	if old != nil {
		before = old.RedisConfigs
	}

	for _, k := range slices.Sorted(maps.Keys(spec.RedisConfigs)) {
		v := spec.RedisConfigs[k]

		prev, had := before[k]
		if had && prev == v {
			continue
		}

		if k == keyDatabases && old != nil {
			return errors.New(errors.InvalidArgument, "redisConfigs key \"databases\" can only be set when the instance is created")
		}

		if err := checkRedisConfig(k, v, spec.MemorySizeGB, version); err != nil {
			return err
		}
	}

	return nil
}

func checkRedisConfig(key, value string, memoryGB int, version string) error {
	rule, ok := redisConfigRules[key]
	if !ok {
		return errors.Newf(errors.InvalidArgument, "redisConfigs key %q is not supported", key)
	}

	if rule.since != "" && !versionAtLeast(version, rule.since) {
		return errors.Newf(errors.InvalidArgument, "redisConfigs key %q needs %s or later", key, rule.since)
	}

	if !validConfigValue(rule.kind, key, value, memoryGB, version) {
		return errors.Newf(errors.InvalidArgument, "invalid value %q for redisConfigs key %q", value, key)
	}

	return nil
}

func validConfigValue(kind configKind, key, value string, memoryGB int, version string) bool {
	switch kind {
	case configYesNo:
		return value == "yes" || value == "no"
	case configCount, configPositive:
		return validCount(kind, key, value)
	case configPolicy:
		return validPolicy(value, version)
	case configMemoryGB:
		f, err := strconv.ParseFloat(value, 64)

		return err == nil && f > 0 && f <= float64(memoryGB)
	case configText:
	}

	return value != ""
}

func validCount(kind configKind, key, value string) bool {
	n, err := strconv.Atoi(value)

	switch {
	case err != nil, n < 0, n == 0 && kind == configPositive:
		return false
	case key == keyDatabases:
		return n <= maxDatabases
	}

	return true
}

func validPolicy(policy, version string) bool {
	switch policy {
	case "noeviction", "allkeys-lru", "volatile-lru", "allkeys-random", "volatile-random", "volatile-ttl":
		return true
	case "allkeys-lfu", "volatile-lfu":
		return versionAtLeast(version, redis40)
	}

	return false
}
