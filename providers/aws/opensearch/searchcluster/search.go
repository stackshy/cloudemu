package searchcluster

import (
	"github.com/stackshy/cloudemu/v2/internal/searchengine"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// engineIndexes returns the matching indexes as the engine reads them. The
// caller holds c.mu.
func (c *Cluster) engineIndexes(names string, o ResolveOptions) ([]*searchengine.Index, error) {
	found, err := c.resolve(names, o)
	if err != nil {
		return nil, err
	}

	out := make([]*searchengine.Index, len(found))
	for i, x := range found {
		out[i] = &x.Index
	}

	return out, nil
}

// Search runs a search body over the matching indexes.
func (c *Cluster) Search(names string, body []byte, o ResolveOptions) (*driver.SearchResult, error) {
	req, err := searchengine.ParseSearch(body)
	if err != nil {
		return nil, err
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.engineIndexes(names, o)
	if err != nil {
		return nil, err
	}

	return c.view().Search(found, req)
}

// Count returns how many documents match the query of a count body.
func (c *Cluster) Count(names string, body []byte, o ResolveOptions) (*driver.CountResult, error) {
	req, err := searchengine.ParseCount(body)
	if err != nil {
		return nil, err
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	found, err := c.engineIndexes(names, o)
	if err != nil {
		return nil, err
	}

	hits, shards, err := c.view().Matches(found, req)
	if err != nil {
		return nil, err
	}

	return &driver.CountResult{Count: len(hits), Shards: shards}, nil
}

// deleteBatch is the scroll size a delete by query works in.
const deleteBatch = 1000

// DeleteByQuery deletes every document that matches the query in body.
func (c *Cluster) DeleteByQuery(names string, body []byte, o ResolveOptions) (*driver.DeleteByQueryResult, error) {
	req, err := searchengine.ParseDeleteByQuery(body)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	found, err := c.engineIndexes(names, o)
	if err != nil {
		return nil, err
	}

	hits, _, err := c.view().Matches(found, req)
	if err != nil {
		return nil, err
	}

	now := c.clock.Now()
	for _, h := range hits {
		c.indexes[h.Index.Name].remove(h.Doc.ID, now)
	}

	return &driver.DeleteByQueryResult{
		Total: len(hits), Deleted: len(hits), Batches: (len(hits) + deleteBatch - 1) / deleteBatch,
		Retries: map[string]int{"bulk": 0, "search": 0}, RequestsPerSec: -1, Failures: []any{},
	}, nil
}
