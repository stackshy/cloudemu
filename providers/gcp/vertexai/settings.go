package vertexai

import (
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

// ragTierBasic is the tier of a location that has chosen none.
const ragTierBasic = "basic"

func cacheConfigName(project string) string { return "projects/" + project + "/cacheConfig" }

func ragConfigName(project, location string) string {
	return "projects/" + project + "/locations/" + location + "/ragEngineConfig"
}

// GetCacheConfig returns the cache setting of a project: caching is on until
// it is turned off.
func (m *Mock) GetCacheConfig(_ context.Context, project string) (*driver.CacheConfig, error) {
	cfg, ok := m.cacheConfigs.Get(cacheConfigName(project))
	if !ok {
		cfg = driver.CacheConfig{Project: project}
	}

	return &cfg, nil
}

// UpdateCacheConfig stores the cache setting of a project.
func (m *Mock) UpdateCacheConfig(
	_ context.Context, in *driver.CacheConfig,
) (*driver.CacheConfig, *driver.Operation, error) {
	cfg := *in
	name := cacheConfigName(cfg.Project)
	m.cacheConfigs.Set(name, cfg)

	return &cfg, m.doneOp("", name, "UpdateCacheConfig", &cfg), nil
}

// GetRAGEngineConfig returns the RAG Engine setting of a location, the basic
// tier until one is chosen.
func (m *Mock) GetRAGEngineConfig(_ context.Context, project, location string) (*driver.RAGEngineConfig, error) {
	cfg, ok := m.ragConfigs.Get(ragConfigName(project, location))
	if !ok {
		cfg = driver.RAGEngineConfig{
			Project: project, Location: location, ManagedDB: map[string]any{ragTierBasic: map[string]any{}},
		}
	}

	return &cfg, nil
}

// UpdateRAGEngineConfig stores the RAG Engine setting of a location.
func (m *Mock) UpdateRAGEngineConfig(
	_ context.Context, in *driver.RAGEngineConfig,
) (*driver.RAGEngineConfig, *driver.Operation, error) {
	tiers := []string{ragTierBasic, "scaled", "unprovisioned", "serverless", "spanner"}

	named := 0

	for tier := range in.ManagedDB {
		if !slices.Contains(tiers, tier) {
			return nil, nil, cerrors.Newf(cerrors.InvalidArgument, "unknown ragManagedDbConfig field %q", tier)
		}

		named++
	}

	if named != 1 {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "ragManagedDbConfig must name exactly one tier")
	}

	cfg := *in
	name := ragConfigName(cfg.Project, cfg.Location)
	m.ragConfigs.Set(name, cfg)

	return &cfg, m.doneOp(cfg.Location, name, "UpdateRagEngineConfig", &cfg), nil
}
