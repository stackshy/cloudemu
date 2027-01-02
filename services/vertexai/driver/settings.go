package driver

import "context"

// CacheConfig is the project-wide setting of generative AI caching.
type CacheConfig struct {
	Project      string
	DisableCache bool
}

// RAGEngineConfig is the RAG Engine setting of a project's location.
type RAGEngineConfig struct {
	Project  string
	Location string
	// ManagedDB is the ragManagedDbConfig, which names one tier.
	ManagedDB map[string]any
}

// settingsAPI reads and writes the Vertex AI settings.
type settingsAPI interface {
	GetCacheConfig(ctx context.Context, project string) (*CacheConfig, error)
	UpdateCacheConfig(ctx context.Context, cfg *CacheConfig) (*CacheConfig, *Operation, error)
	GetRAGEngineConfig(ctx context.Context, project, location string) (*RAGEngineConfig, error)
	UpdateRAGEngineConfig(ctx context.Context, cfg *RAGEngineConfig) (*RAGEngineConfig, *Operation, error)
}
