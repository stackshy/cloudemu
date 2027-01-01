package driver

import (
	"context"
	"time"
)

// Databases manages the databases of a cluster.
type Databases interface {
	// CreateOrUpdateDatabase creates or replaces a database.
	CreateOrUpdateDatabase(ctx context.Context, cluster ClusterRef, name string, in DatabaseInput) (db *Database, created bool, err error)
	// UpdateDatabase replaces the settings in given and keeps the others.
	UpdateDatabase(ctx context.Context, cluster ClusterRef, name string, in DatabaseInput) (*Database, error)
	// GetDatabase returns one database.
	GetDatabase(ctx context.Context, cluster ClusterRef, name string) (*Database, error)
	// ListDatabases returns the databases of a cluster, ordered by name.
	ListDatabases(ctx context.Context, cluster ClusterRef) ([]Database, error)
	// DeleteDatabase deletes a database.
	DeleteDatabase(ctx context.Context, cluster ClusterRef, name string) (existed bool, err error)
	// CheckDatabaseName reports whether a new database of the cluster can take
	// name. A missing cluster is NotFound.
	CheckDatabaseName(ctx context.Context, cluster ClusterRef, name string) (NameCheck, error)
}

// DatabaseInput is the settable part of a database. The periods are ISO 8601
// durations. A create without a location takes the cluster's.
type DatabaseInput struct {
	Location         string
	SoftDeletePeriod string
	HotCachePeriod   string
	IsFollowed       *bool
}

// Database is a read-write database of a cluster.
type Database struct {
	Subscription     string    `json:"subscription"`
	ResourceGroup    string    `json:"resourceGroup"`
	ClusterName      string    `json:"clusterName"`
	Name             string    `json:"name"`
	Location         string    `json:"location"`
	SoftDeletePeriod string    `json:"softDeletePeriod,omitempty"`
	HotCachePeriod   string    `json:"hotCachePeriod,omitempty"`
	IsFollowed       *bool     `json:"isFollowed,omitempty"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}
