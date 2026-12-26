package cosmosdb

import dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"

// containerAttrs holds the Cosmos-only container properties the generic
// database driver has no concept of (default TTL, unique key policy,
// indexing policy). The provider keeps them and applies them.
type containerAttrs struct {
	// defaultTTL is ContainerProperties.DefaultTimeToLive. nil means TTL is
	// disabled for the container (the real default): item-level "ttl" values
	// are then inert, matching real Cosmos.
	defaultTTL *int32
	uniqueKeys []uniqueKeyDef
	// indexingPolicy is ContainerProperties.IndexingPolicy, kept verbatim so it
	// round-trips on a container read/list. nil when none was declared.
	indexingPolicy map[string]any
}

// setContainerAttrs stores the attributes of a container, as its create and
// its replace do. table is the qualified name (see qualify).
func (h *Handler) setContainerAttrs(table string, ttl *int32, uk *uniqueKeyPolicy, indexing map[string]any) {
	settings := dbdriver.CosmosContainerSettings{DefaultTTL: ttl, IndexingPolicy: indexing}

	if uk != nil {
		for _, k := range uk.UniqueKeys {
			settings.UniqueKeys = append(settings.UniqueKeys, k.Paths)
		}
	}

	h.db.Meta().SetContainerSettings(table, settings)
}

func (h *Handler) containerAttrs(table string) containerAttrs {
	settings := h.db.Meta().ContainerSettings(table)
	out := containerAttrs{defaultTTL: settings.DefaultTTL, indexingPolicy: settings.IndexingPolicy}

	for _, paths := range settings.UniqueKeys {
		out.uniqueKeys = append(out.uniqueKeys, uniqueKeyDef{Paths: paths})
	}

	return out
}
