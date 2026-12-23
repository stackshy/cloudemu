package searchengine

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Defaults of an index on Amazon OpenSearch Service: five primary shards with
// one replica each
// (https://docs.aws.amazon.com/opensearch-service/latest/developerguide/bp-sharding.html).
const (
	defaultShards     = 5
	defaultReplicas   = 1
	maxShards         = 1024
	maxIndexNameBytes = 255
)

const (
	settingShards       = "index.number_of_shards"
	settingReplicas     = "index.number_of_replicas"
	settingResultWindow = "index.max_result_window"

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

	e := badRequest(typeInvalidIndexName, "Invalid index name [%s], %s", name, rules[i].why)
	e.Meta = map[string]any{keyIndex: name, keyIndexUUID: uuidUnknown}

	return e
}

// CreateIndex creates an index from a create-index body: settings and
// mappings, both optional.
func (c *Cluster) CreateIndex(name string, body []byte) error {
	req, err := decodeObject(body)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	return c.createIndex(name, req)
}

func (c *Cluster) createIndex(name string, req map[string]any) error {
	if err := ValidateIndexName(name); err != nil {
		return err
	}

	if old := c.indexes[name]; old != nil {
		e := badRequest(TypeIndexExists, "index [%s/%s] already exists", name, old.uuid)
		e.Meta = map[string]any{keyIndex: name, keyIndexUUID: old.uuid}

		return e
	}

	x := &index{
		name: name, uuid: randomID(uuidBytes), created: c.clock.Now().UTC(),
		createdBy: ParseVersion(c.profile.Load().EngineVersion).internalID(),
		settings:  map[string]any{}, mapping: map[string]any{},
		docs: map[string]*document{}, deleted: map[string]tombstone{},
		shards: defaultShards, replicas: defaultReplicas,
	}

	if err := x.applyBody(req); err != nil {
		return err
	}

	c.indexes[name] = x

	return nil
}

// applyBody applies a create-index body to a new index.
func (x *index) applyBody(req map[string]any) error {
	parts, err := createParts(req)
	if err != nil {
		return err
	}

	if x.settings, err = flattenSettings(parts[keySettings]); err != nil {
		return err
	}

	// A null setting asks for the default.
	maps.DeleteFunc(x.settings, func(_ string, v any) bool { return v == nil })

	if serr := x.readShardSettings(); serr != nil {
		return serr
	}

	x.mapping = cloneMap(parts[keyMappings])
	x.schema, err = x.newSchema(x.mapping)

	return err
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
			return nil, Unsupported("index aliases")
		}

		parts[k] = obj
	}

	return parts, nil
}

func (x *index) readShardSettings() error {
	var err error

	if x.shards, err = x.boundedSetting(settingShards, defaultShards, 1); err != nil {
		return err
	}

	if x.shards > maxShards {
		return illegal("Failed to parse value [%d] for setting [%s] must be <= %d", x.shards, settingShards, maxShards)
	}

	x.replicas, err = x.boundedSetting(settingReplicas, defaultReplicas, 0)

	return err
}

func (x *index) boundedSetting(key string, def, lowest int) (int, error) {
	raw, ok := x.settings[key]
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

// intSetting reads a positive integer setting.
func (x *index) intSetting(key string, def int) int {
	if n, err := strconv.Atoi(scalarString(x.settings[key])); err == nil && n > 0 {
		return n
	}

	return def
}

// flattenSettings turns nested or dotted settings into "index."-prefixed
// dotted keys with string values, the form OpenSearch stores.
func flattenSettings(in map[string]any) (map[string]any, error) {
	out := map[string]any{}
	flattenInto(out, "", in)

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
		return Unsupported("the index setting [%s]", key)
	}

	for _, p := range []string{"index.blocks.", "index.sort.", "index.similarity."} {
		if strings.HasPrefix(key, p) {
			return Unsupported("the index setting [%s]", key)
		}
	}

	return nil
}

// nestedSettings renders the stored settings as the nested object the API
// returns.
func (x *index) nestedSettings() map[string]any {
	flat := maps.Clone(x.settings)
	flat[settingShards] = strconv.Itoa(x.shards)
	flat[settingReplicas] = strconv.Itoa(x.replicas)
	flat["index.uuid"] = x.uuid
	flat["index.provided_name"] = x.name
	flat["index.creation_date"] = strconv.FormatInt(x.created.UnixMilli(), 10)
	flat["index.version.created"] = strconv.Itoa(x.createdBy)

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

// IndexExists reports whether every named index exists.
func (c *Cluster) IndexExists(names string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.resolve(names, ResolveOptions{ForbidNoIndices: true})

	return err == nil && len(found) > 0
}

// IndexParts selects what GetIndex returns.
type IndexParts struct{ Settings, Mappings, Aliases bool }

// GetIndex describes the matching indexes, keyed by index name.
func (c *Cluster) GetIndex(names string, parts IndexParts, o ResolveOptions) (map[string]any, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return nil, err
	}

	out := make(map[string]any, len(found))

	for _, x := range found {
		desc := map[string]any{}
		if parts.Settings {
			desc[keySettings] = x.nestedSettings()
		}

		if parts.Mappings {
			desc[keyMappings] = cloneMap(x.mapping)
		}

		if parts.Aliases {
			desc[keyAliases] = map[string]any{}
		}

		out[x.name] = desc
	}

	return out, nil
}

// DeleteIndex deletes the matching indexes with their documents.
func (c *Cluster) DeleteIndex(names string, o ResolveOptions) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return err
	}

	for _, x := range found {
		delete(c.indexes, x.name)
	}

	return nil
}

// PutMapping merges new fields into the mapping of the matching indexes. It
// changes all of them or none.
func (c *Cluster) PutMapping(names string, body []byte, o ResolveOptions) error {
	update, err := decodeObject(body)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return err
	}

	mappings := make([]map[string]any, len(found))
	schemas := make([]*schema, len(found))

	for i, x := range found {
		if mappings[i], err = mergeMapping(x.mapping, update); err != nil {
			return err
		}

		if schemas[i], err = x.newSchema(mappings[i]); err != nil {
			return err
		}
	}

	for i, x := range found {
		x.mapping, x.schema, x.remapSeq = mappings[i], schemas[i], x.nextSeq
	}

	return nil
}

// PutSettings updates the dynamic settings of the matching indexes. It changes
// all of them or none.
func (c *Cluster) PutSettings(names string, body []byte, o ResolveOptions) error {
	req, err := decodeObject(body)
	if err != nil {
		return err
	}

	if nested, ok := req[keySettings].(map[string]any); ok && len(req) == 1 {
		req = nested
	}

	update, err := flattenSettings(req)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return err
	}

	next := make([]*index, len(found))

	for i, x := range found {
		if next[i], err = x.withSettings(update); err != nil {
			return err
		}
	}

	for i, x := range found {
		x.settings, x.replicas = next[i].settings, next[i].replicas
	}

	return nil
}

// withSettings returns a shallow copy of x with update applied.
func (x *index) withSettings(update map[string]any) (*index, error) {
	out := *x
	out.settings = maps.Clone(x.settings)

	for k, v := range update {
		if k == settingShards || k == "index.codec" || strings.HasPrefix(k, "index.analysis.") {
			return nil, illegal("Can't update non dynamic settings [[%s]] for open indices [[%s/%s]]", k, x.name, x.uuid)
		}

		if v == nil {
			delete(out.settings, k)
		} else {
			out.settings[k] = v
		}
	}

	return &out, out.readShardSettings()
}

// Refresh checks that the named indexes exist and returns how many shard
// copies a refresh covers. Writes are already searchable.
func (c *Cluster) Refresh(names string, o ResolveOptions) (ShardResult, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return ShardResult{}, err
	}

	var out ShardResult

	for _, x := range found {
		out.Total += x.shards * (1 + x.replicas)
		out.Successful += x.shards * (1 + c.profile.Load().assignedReplicas(x))
	}

	return out, nil
}
