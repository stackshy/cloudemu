package searchcluster

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/searchengine"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// CreateIndex creates an index from a create-index body: settings and
// mappings, both optional.
func (c *Cluster) CreateIndex(name string, body []byte) error {
	req, err := searchengine.DecodeObject(body)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	return c.createIndex(name, req)
}

func (c *Cluster) createIndex(name string, req map[string]any) error {
	if err := searchengine.ValidateIndexName(name); err != nil {
		return err
	}

	if old := c.indexes[name]; old != nil {
		return driver.NewSearchError(cerrors.AlreadyExists, driver.TypeIndexExists,
			"index ["+name+"/"+old.UUID+"] already exists", driver.SearchFailure{Meta: old.Meta()})
	}

	settings, mapping, err := searchengine.ParseIndexBody(req)
	if err != nil {
		return err
	}

	x := &index{
		Index: searchengine.Index{
			Name: name, UUID: randomID(uuidBytes), Settings: settings, Mapping: mapping,
			Docs: map[string]*searchengine.Document{},
		},
		created: c.clock.Now().UTC(), createdBy: c.Version().InternalID(), deleted: map[string]tombstone{},
	}

	if serr := x.CheckSettings(); serr != nil {
		return serr
	}

	if x.Schema, err = x.CompileMapping(mapping); err != nil {
		return err
	}

	c.indexes[name] = x

	return nil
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
			desc["settings"] = x.DescribeSettings(x.created.UnixMilli(), x.createdBy)
		}

		if parts.Mappings {
			desc["mappings"] = searchengine.CloneMap(x.Mapping)
		}

		if parts.Aliases {
			desc["aliases"] = map[string]any{}
		}

		out[x.Name] = desc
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
		delete(c.indexes, x.Name)
	}

	return nil
}

// PutMapping merges new fields into the mapping of the matching indexes. It
// changes all of them or none.
func (c *Cluster) PutMapping(names string, body []byte, o ResolveOptions) error {
	update, err := searchengine.DecodeObject(body)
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
	schemas := make([]*searchengine.Schema, len(found))

	for i, x := range found {
		if mappings[i], err = searchengine.MergeMapping(x.Mapping, update); err != nil {
			return err
		}

		if schemas[i], err = x.CompileMapping(mappings[i]); err != nil {
			return err
		}
	}

	for i, x := range found {
		x.Mapping, x.Schema, x.remapSeq = mappings[i], schemas[i], x.nextSeq
	}

	return nil
}

// PutSettings updates the dynamic settings of the matching indexes. It changes
// all of them or none.
func (c *Cluster) PutSettings(names string, body []byte, o ResolveOptions) error {
	req, err := searchengine.DecodeObject(body)
	if err != nil {
		return err
	}

	update, err := searchengine.ParseSettings(req)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return err
	}

	next := make([]map[string]any, len(found))

	for i, x := range found {
		if next[i], err = x.UpdateSettings(update); err != nil {
			return err
		}

		changed := searchengine.Index{Settings: next[i]}
		if err := changed.CheckSettings(); err != nil {
			return err
		}
	}

	for i, x := range found {
		x.Settings = next[i]
	}

	return nil
}

// Refresh checks that the named indexes exist and returns how many shard
// copies a refresh covers. Writes are already searchable.
func (c *Cluster) Refresh(names string, o ResolveOptions) (*driver.ShardResult, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.resolve(names, o)
	if err != nil {
		return nil, err
	}

	out := &driver.ShardResult{}

	for _, x := range found {
		out.Total += x.Shards() * (1 + x.Replicas())
		out.Successful += x.Shards() * (1 + c.profile.assignedReplicas(x))
	}

	return out, nil
}
