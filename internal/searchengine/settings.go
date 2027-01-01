package searchengine

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// Defaults of an index on Amazon OpenSearch Service: five primary shards with
// one replica each
// (https://docs.aws.amazon.com/opensearch-service/latest/developerguide/bp-sharding.html).
const (
	defaultShards     = 5
	defaultReplicas   = 1
	maxShards         = 1024
	maxIndexNameBytes = 255
	defaultMaxTerms   = 65536
	defaultGCDeletes  = time.Minute
)

const (
	settingShards       = "index.number_of_shards"
	settingReplicas     = "index.number_of_replicas"
	settingResultWindow = "index.max_result_window"

	settingMaxTerms  = "index.max_terms_count"
	settingGCDeletes = "index.gc_deletes"

	settingFieldLimit      = "index.mapping.total_fields.limit"
	settingDepthLimit      = "index.mapping.depth.limit"
	settingCoerce          = "index.mapping.coerce"
	settingIgnoreMalformed = "index.mapping.ignore_malformed"

	keySettings = "settings"
	keyMappings = "mappings"
	keyAliases  = "aliases"
)

// ValidateIndexName applies the index naming rules.
func ValidateIndexName(name string) error {
	type rule struct {
		broken bool
		why    string
	}

	rules := []rule{
		{name == "", "must not be empty"},
		{name == "." || name == "..", "must not be '.' or '..'"},
		{strings.IndexAny(name, "_-+") == 0, "must not start with '_', '-', or '+'"},
		{
			strings.ContainsAny(name, "\\/*?\"<>| ,"),
			`must not contain the following characters [ , ", *, \, <, |, ,, >, /, ?]`,
		},
		{strings.Contains(name, "#"), "must not contain '#'"},
		{strings.Contains(name, ":"), "must not contain ':'"},
		{strings.ContainsFunc(name, unicode.IsUpper), "must be lowercase"},
		{len(name) > maxIndexNameBytes, "index name is too long, (" + strconv.Itoa(len(name)) + " > 255)"},
	}

	i := slices.IndexFunc(rules, func(r rule) bool { return r.broken })
	if i < 0 {
		return nil
	}

	return rejected(typeInvalidIndexName, driver.SearchFailure{Meta: map[string]any{keyIndex: name, keyIndexUUID: uuidUnknown}},
		"Invalid index name [%s], %s", name, rules[i].why)
}

// createParts splits a create-index body into its settings and mappings.
func createParts(req map[string]any) (map[string]map[string]any, error) {
	parts := map[string]map[string]any{}

	for _, k := range slices.Sorted(maps.Keys(req)) {
		obj, ok := req[k].(map[string]any)

		switch {
		case k != keySettings && k != keyMappings && k != keyAliases:
			return nil, parsing("unknown key [%s] for create index", k)
		case !ok && req[k] != nil:
			return nil, parsing("key [%s] must be an object", k)
		case k == keyAliases && len(obj) > 0:
			return nil, driver.Unsupported("index aliases")
		}

		parts[k] = obj
	}

	return parts, nil
}

// ParseIndexBody reads a create-index body into the settings and the mapping of
// the index, without the settings that ask for the default.
func ParseIndexBody(req map[string]any) (settings, mapping map[string]any, err error) {
	parts, err := createParts(req)
	if err != nil {
		return nil, nil, err
	}

	if settings, err = FlattenSettings(parts[keySettings]); err != nil {
		return nil, nil, err
	}

	maps.DeleteFunc(settings, func(_ string, v any) bool { return v == nil })

	return settings, CloneMap(parts[keyMappings]), nil
}

// ParseSettings reads the body of a settings update.
func ParseSettings(req map[string]any) (map[string]any, error) {
	if nested, ok := req[keySettings].(map[string]any); ok && len(req) == 1 {
		req = nested
	}

	return FlattenSettings(req)
}

// CheckSettings checks the values of the settings the engine reads.
func (x *Index) CheckSettings() error {
	for _, k := range []string{settingCoerce, settingIgnoreMalformed} {
		if v, ok := x.Settings[k]; ok {
			if _, err := boolOption(v); err != nil {
				return illegal("Failed to parse value [%s] as only [true] or [false] are allowed.", scalarString(v))
			}
		}
	}

	for _, s := range []struct {
		key         string
		def, lowest int
	}{
		{settingResultWindow, defaultResultWindow, 1}, {settingFieldLimit, defaultFieldLimit, 0},
		{settingDepthLimit, defaultDepthLimit, 1}, {settingMaxTerms, defaultMaxTerms, 1}, {settingReplicas, defaultReplicas, 0},
	} {
		if _, err := x.boundedSetting(s.key, s.def, s.lowest); err != nil {
			return err
		}
	}

	if _, err := x.GCDeletes(); err != nil {
		return err
	}

	shards, err := x.boundedSetting(settingShards, defaultShards, 1)
	if err != nil {
		return err
	}

	if shards > maxShards {
		return illegal("Failed to parse value [%d] for setting [%s] must be <= %d", shards, settingShards, maxShards)
	}

	return nil
}

// GCDeletes is how long the version of a deleted document is remembered. It is
// negative for an index that forgets it at once.
func (x *Index) GCDeletes() (time.Duration, error) {
	raw, ok := x.Settings[settingGCDeletes]
	if !ok {
		return defaultGCDeletes, nil
	}

	d, err := parseTime(settingGCDeletes, scalarString(raw))
	if err == nil && d < -time.Millisecond {
		err = illegal("failed to parse value [%s] for setting [%s], must be >= [-1]", scalarString(raw), settingGCDeletes)
	}

	return d, err
}

func (x *Index) depthLimit() (int, error) {
	return x.boundedSetting(settingDepthLimit, defaultDepthLimit, 1)
}

// Shards is the number of primary shards of an index that CheckSettings accepts.
func (x *Index) Shards() int {
	n, _ := x.boundedSetting(settingShards, defaultShards, 1)

	return n
}

// Replicas is the number of copies of each shard besides the primary.
func (x *Index) Replicas() int {
	n, _ := x.boundedSetting(settingReplicas, defaultReplicas, 0)

	return n
}

func (x *Index) boundedSetting(key string, def, lowest int) (int, error) {
	raw, ok := x.Settings[key]
	if !ok {
		return def, nil
	}

	n, err := strconv.ParseInt(scalarString(raw), 10, 32)
	if err != nil {
		return 0, illegal("Failed to parse value [%s] for setting [%s]", scalarString(raw), key)
	}

	if int(n) < lowest {
		return 0, illegal("Failed to parse value [%d] for setting [%s] must be >= %d", n, key, lowest)
	}

	return int(n), nil
}

// FlattenSettings turns nested or dotted settings into "index."-prefixed
// dotted keys with string values, the form OpenSearch stores.
func FlattenSettings(in map[string]any) (map[string]any, error) {
	out := flatten(in)
	norm := make(map[string]any, len(out))

	for k, v := range out {
		if !strings.HasPrefix(k, "index.") {
			k = "index." + k
		}

		if err := checkSetting(k, v == nil); err != nil {
			return nil, err
		}

		norm[k] = v
	}

	return norm, nil
}

// flatten returns the dotted form of nested settings.
func flatten(in map[string]any) map[string]any {
	out := map[string]any{}
	flattenInto(out, "", in)

	return out
}

func flattenInto(out map[string]any, prefix string, in map[string]any) {
	for k, v := range in {
		switch t := v.(type) {
		case map[string]any:
			flattenInto(out, prefix+k+".", t)
		case []any:
			out[prefix+k] = stringList(t)
		case nil:
			out[prefix+k] = nil
		default:
			out[prefix+k] = scalarString(v)
		}
	}
}

// checkSetting rejects the settings that change what a request returns in a
// way the engine does not implement, and those only the cluster sets. A null
// value resets a setting to its default, which the engine does implement.
func checkSetting(key string, isNull bool) error {
	switch key {
	case "index.uuid", "index.creation_date", "index.provided_name", "index.version.created":
		return illegal("private index setting [%s] can not be set explicitly", key)
	}

	if isNull {
		return nil
	}

	switch key {
	case "index.default_pipeline", "index.final_pipeline", "index.search.default_pipeline":
		return driver.Unsupported("the index setting [%s]", key)
	}

	for _, p := range []string{"index.blocks.", "index.sort.", "index.similarity."} {
		if strings.HasPrefix(key, p) {
			return driver.Unsupported("the index setting [%s]", key)
		}
	}

	return nil
}

// UpdateSettings returns the settings with update applied. A null value resets
// a setting to its default.
func (x *Index) UpdateSettings(update map[string]any) (map[string]any, error) {
	out := maps.Clone(x.Settings)

	for k, v := range update {
		if slices.Contains([]string{settingShards, settingCoerce, settingIgnoreMalformed, "index.codec"}, k) ||
			strings.HasPrefix(k, "index.analysis.") {
			return nil, illegal("Can't update non dynamic settings [[%s]] for open indices [[%s/%s]]", k, x.Name, x.UUID)
		}

		if v == nil {
			delete(out, k)
		} else {
			out[k] = v
		}
	}

	return out, nil
}

// DescribeSettings renders the settings, with the private ones the cluster set,
// as the nested object the API returns.
func (x *Index) DescribeSettings(createdMillis int64, createdBy int) map[string]any {
	flat := maps.Clone(x.Settings)
	flat[settingShards] = strconv.Itoa(x.Shards())
	flat[settingReplicas] = strconv.Itoa(x.Replicas())
	flat["index.uuid"] = x.UUID
	flat["index.provided_name"] = x.Name
	flat["index.creation_date"] = strconv.FormatInt(createdMillis, 10)
	flat["index.version.created"] = strconv.Itoa(createdBy)

	return nestKeys(flat)
}

func nestKeys(flat map[string]any) map[string]any {
	out := map[string]any{}

	for _, k := range slices.Sorted(maps.Keys(flat)) {
		if flat[k] == nil {
			continue
		}

		node := out
		parts := strings.Split(k, ".")

		for i, p := range parts[:len(parts)-1] {
			next, ok := node[p].(map[string]any)
			if !ok && node[p] != nil {
				// "a" and "a.b" are both set: keep the rest dotted.
				parts = append(parts[:i:i], strings.Join(parts[i:], "."))

				break
			}

			if !ok {
				next = map[string]any{}
				node[p] = next
			}

			node = next
		}

		if list, ok := flat[k].([]string); ok {
			node[parts[len(parts)-1]] = slices.Clone(list)
		} else {
			node[parts[len(parts)-1]] = flat[k]
		}
	}

	return out
}
