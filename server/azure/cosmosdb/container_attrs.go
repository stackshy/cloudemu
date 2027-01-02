package cosmosdb

import dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"

// containerAttrs holds the Cosmos-only container properties the generic
// database driver has no concept of (default TTL, unique key policy,
// indexing policy, and the extra data-plane settings). The provider keeps them
// and the handler round-trips them.
type containerAttrs struct {
	// defaultTTL is ContainerProperties.DefaultTimeToLive. nil means TTL is
	// disabled for the container (the real default): item-level "ttl" values
	// are then inert, matching real Cosmos.
	defaultTTL *int32
	uniqueKeys []uniqueKeyDef
	// indexingPolicy is ContainerProperties.IndexingPolicy, kept verbatim so it
	// round-trips on a container read/list. nil when none was declared.
	indexingPolicy           map[string]any
	conflictResolutionPolicy map[string]any
	computedProperties       []map[string]any
	vectorEmbeddingPolicy    map[string]any
	fullTextPolicy           map[string]any
	geospatialConfig         map[string]any
	analyticalStorageTTL     *int32
}

func uniqueKeysFromPolicy(uk *uniqueKeyPolicy) []uniqueKeyDef {
	if uk == nil {
		return nil
	}

	return uk.UniqueKeys
}

// containerAttrsFromResource reads the container settings off a data-plane
// create body.
func containerAttrsFromResource(c *containerResource) containerAttrs {
	return containerAttrs{
		defaultTTL:               c.DefaultTTL,
		uniqueKeys:               uniqueKeysFromPolicy(c.UniqueKeyPolicy),
		indexingPolicy:           c.IndexingPolicy,
		conflictResolutionPolicy: c.ConflictResolutionPolicy,
		computedProperties:       c.ComputedProperties,
		vectorEmbeddingPolicy:    c.VectorEmbeddingPolicy,
		fullTextPolicy:           c.FullTextPolicy,
		geospatialConfig:         c.GeospatialConfig,
		analyticalStorageTTL:     c.AnalyticalStorageTTL,
	}
}

// setContainerAttrs stores the attributes of a container, as its create and
// its replace do. table is the qualified name (see qualify).
func (h *Handler) setContainerAttrs(table string, attrs *containerAttrs) {
	settings := dbdriver.CosmosContainerSettings{
		DefaultTTL:               attrs.defaultTTL,
		IndexingPolicy:           attrs.indexingPolicy,
		ConflictResolutionPolicy: attrs.conflictResolutionPolicy,
		ComputedProperties:       attrs.computedProperties,
		VectorEmbeddingPolicy:    attrs.vectorEmbeddingPolicy,
		FullTextPolicy:           attrs.fullTextPolicy,
		GeospatialConfig:         attrs.geospatialConfig,
		AnalyticalStorageTTL:     attrs.analyticalStorageTTL,
	}

	for _, key := range attrs.uniqueKeys {
		settings.UniqueKeys = append(settings.UniqueKeys, key.Paths)
	}

	h.db.Meta().SetContainerSettings(table, settings)
}

func (h *Handler) containerAttrs(table string) containerAttrs {
	settings := h.db.Meta().ContainerSettings(table)
	out := containerAttrs{
		defaultTTL:               settings.DefaultTTL,
		indexingPolicy:           settings.IndexingPolicy,
		conflictResolutionPolicy: settings.ConflictResolutionPolicy,
		computedProperties:       settings.ComputedProperties,
		vectorEmbeddingPolicy:    settings.VectorEmbeddingPolicy,
		fullTextPolicy:           settings.FullTextPolicy,
		geospatialConfig:         settings.GeospatialConfig,
		analyticalStorageTTL:     settings.AnalyticalStorageTTL,
	}

	for _, paths := range settings.UniqueKeys {
		out.uniqueKeys = append(out.uniqueKeys, uniqueKeyDef{Paths: paths})
	}

	return out
}
