package cosmosdb

import (
	"fmt"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/itemindex"
)

// uniqueRangeChunk is how many documents a unique key lookup reads at a time.
const uniqueRangeChunk = 4

// checkUniqueKeys enforces the container's unique keys on writes, before they
// are stored. Real Cosmos scopes a unique key constraint to a single
// partition-key value, so only documents sharing a partition collide; a
// document missing one of the constraint's paths never does (real Cosmos
// ignores an unset property when checking uniqueness, rather than treating it
// as a matching null). The caller holds td.mu.
func (td *tableData) checkUniqueKeys(keys [][]string, writes []docWrite) error {
	final := make(map[string]map[string]any, len(writes))
	for _, w := range writes {
		final[w.key] = w.doc
	}

	for _, paths := range keys {
		view := td.uniqueView(paths)
		taken := make(map[string]bool, len(final))

		for _, doc := range final {
			tuple, ok := uniqueTuple(td.config.PartitionKey, paths, doc)
			if !ok {
				continue
			}

			if taken[tuple] || td.holdsTuple(view, tuple, final) {
				return cerrors.New(cerrors.AlreadyExists, "unique index constraint violation")
			}

			taken[tuple] = true
		}
	}

	return nil
}

// holdsTuple reports whether a stored document that the writes leave alone has
// the tuple.
func (td *tableData) holdsTuple(view, tuple string, writes map[string]map[string]any) bool {
	held := false

	td.items.RangeViewFrom(view, tuple, uniqueRangeChunk, func(entry string, doc map[string]any) bool {
		if !strings.HasPrefix(entry, tuple) {
			return false
		}

		_, written := writes[itemKey(&td.config, doc)]
		held = !written

		return written
	})

	return held
}

// uniqueView returns the name of the view that orders the documents by a
// unique key, so that a write looks up its tuple instead of reading the whole
// container. The first write after the key was set adds the view.
func (td *tableData) uniqueView(paths []string) string {
	name := "unique key " + strings.Join(paths, ",")
	if td.items.HasView(name) {
		return name
	}

	partitionKey := td.config.PartitionKey

	td.items.AddView(name, func(key string, doc map[string]any) (string, bool) {
		tuple, ok := uniqueTuple(partitionKey, paths, doc)

		return tuple + key, ok
	})

	return name
}

// uniqueTuple encodes the partition of a document and its values of a unique
// key. No tuple is the prefix of another one.
func uniqueTuple(partitionKey string, paths []string, doc map[string]any) (string, bool) {
	vals := make([]any, 0, len(paths)+1)

	if partitionKey == "" {
		vals = append(vals, "")
	} else {
		vals = append(vals, fmt.Sprintf("%v", doc[partitionKey]))
	}

	for _, p := range paths {
		v, ok := uniqueKeyValue(doc, p)
		if !ok {
			return "", false
		}

		vals = append(vals, fmt.Sprintf("%v", v))
	}

	return itemindex.Key(vals...), true
}

// uniqueKeyValue walks a Cosmos property path ("/a/b") over nested maps.
func uniqueKeyValue(item map[string]any, path string) (any, bool) {
	var cur any = item

	for _, seg := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}

		v, ok := m[seg]
		if !ok {
			return nil, false
		}

		cur = v
	}

	return cur, true
}
