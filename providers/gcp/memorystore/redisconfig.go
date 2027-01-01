package memorystore

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// redisConfigRule is the first Redis version that accepts a key, empty for all
// of them, and a check of its value against the instance memory in GB.
type redisConfigRule struct {
	since string
	valid func(value string, memoryGB int, version string) bool
}

const (
	keyDatabases = "databases"

	maxDatabases       = 100
	minTimeout         = 120
	minMaxmemoryShare  = 0.2
	maxPercent         = 100
	notifyEventLetters = "KEg$lshzxeA"
)

// redisConfigRules lists the modifiable redisConfigs keys and the values the
// supported-configurations page allows.
//
//nolint:gochecknoglobals // immutable lookup table
var redisConfigRules = map[string]redisConfigRule{
	"maxmemory-gb":             {redis40, validMaxmemoryGB},
	"maxmemory-policy":         {"", validPolicy},
	"notify-keyspace-events":   {"", validNotifyEvents},
	"timeout":                  {"", validTimeout},
	keyDatabases:               {"", validDatabases},
	"activedefrag":             {redis40, validYesNo},
	"lfu-decay-time":           {redis40, validPositive},
	"lfu-log-factor":           {redis40, validPositive},
	"stream-node-max-bytes":    {redis50, validCount},
	"stream-node-max-entries":  {redis50, validCount},
	"lazyfree-lazy-eviction":   {redis70, validYesNo},
	"lazyfree-lazy-expire":     {redis70, validYesNo},
	"lazyfree-lazy-user-del":   {redis70, validYesNo},
	"lazyfree-lazy-user-flush": {redis70, validYesNo},
	"maxmemory-clients":        {redis70, validPercent},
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

	if !rule.valid(value, memoryGB, version) {
		return errors.Newf(errors.InvalidArgument, "invalid value %q for redisConfigs key %q", value, key)
	}

	return nil
}

func parseLong(value string) (int64, bool) {
	n, err := strconv.ParseInt(value, 10, 64)

	return n, err == nil
}

func validYesNo(value string, _ int, _ string) bool {
	return value == "yes" || value == "no"
}

func validCount(value string, _ int, _ string) bool {
	n, ok := parseLong(value)

	return ok && n >= 0
}

func validPositive(value string, _ int, _ string) bool {
	n, ok := parseLong(value)

	return ok && n > 0
}

func validDatabases(value string, _ int, _ string) bool {
	n, ok := parseLong(value)

	return ok && n >= 1 && n <= maxDatabases
}

// validTimeout takes 0 (never) or at least 120 seconds.
func validTimeout(value string, _ int, _ string) bool {
	n, ok := parseLong(value)

	return ok && (n == 0 || n >= minTimeout)
}

// validMaxmemoryGB takes a size between 20% and all of the instance memory.
func validMaxmemoryGB(value string, memoryGB int, _ string) bool {
	f, err := strconv.ParseFloat(value, 64)

	return err == nil && f >= minMaxmemoryShare*float64(memoryGB) && f <= float64(memoryGB)
}

// validPercent takes a whole percentage such as "10%".
func validPercent(value string, _ int, _ string) bool {
	digits, ok := strings.CutSuffix(value, "%")
	n, isInt := parseLong(digits)

	return ok && isInt && n >= 0 && n <= maxPercent
}

// validNotifyEvents takes "" (notifications off) or a set of event letters.
func validNotifyEvents(value string, _ int, _ string) bool {
	for _, r := range value {
		if !strings.ContainsRune(notifyEventLetters, r) {
			return false
		}
	}

	return true
}

func validPolicy(policy string, _ int, version string) bool {
	switch policy {
	case "noeviction", "allkeys-lru", "volatile-lru", "allkeys-random", "volatile-random", "volatile-ttl":
		return true
	case "allkeys-lfu", "volatile-lfu":
		return versionAtLeast(version, redis40)
	}

	return false
}
