package driver

import (
	"context"
	"encoding/json"
	"time"
)

// ServingEndpoints holds the model serving endpoints of a workspace, by name.
// It is an optional capability of a DataPlane, found by type assertion.
type ServingEndpoints interface {
	CreateServingEndpoint(ctx context.Context, workspaceID string, cfg ServingEndpointConfig) (*ServingEndpoint, error)
	GetServingEndpoint(ctx context.Context, workspaceID, name string) (*ServingEndpoint, error)
	ListServingEndpoints(ctx context.Context, workspaceID string) ([]ServingEndpoint, error)
	// UpdateServingConfig replaces what the endpoint serves.
	UpdateServingConfig(ctx context.Context, workspaceID, name string, cfg ServingConfig) (*ServingEndpoint, error)
	// PatchServingTags sets and removes tags and returns the ones left.
	PatchServingTags(ctx context.Context, workspaceID, name string, add []ServingTag, remove []string) ([]ServingTag, error)
	DeleteServingEndpoint(ctx context.Context, workspaceID, name string) error
}

// ServingEndpointConfig describes a new endpoint.
type ServingEndpointConfig struct {
	Name        string
	Description string
	Config      ServingConfig
	Tags        []ServingTag
}

// ServingConfig says which models an endpoint serves.
type ServingConfig struct {
	Entities []ServedEntity
	Models   []ServedEntity  // the older name of Entities
	Traffic  json.RawMessage `json:",omitempty"`
}

// ServedEntity is one model behind an endpoint.
type ServedEntity struct {
	Name    string // from Entity and Version when empty
	Entity  string
	Version string
	// Settings is the JSON object of the settings, which the emulator keeps but
	// does not read.
	Settings json.RawMessage `json:",omitempty"`
}

// ServingTag is a tag of an endpoint.
type ServingTag struct {
	Key   string
	Value string
}

// ServingEndpoint is a model serving endpoint.
type ServingEndpoint struct {
	ServingEndpointConfig
	ID            string
	Creator       string
	ConfigVersion int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
}
