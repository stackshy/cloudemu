package driver

import (
	"context"
	"time"
)

// Indexes manages the index of the region.
type Indexes interface {
	// CreateIndex returns the index of the region, making it when it is
	// missing, and sets its tags when given.
	CreateIndex(ctx context.Context, tags map[string]string) (*Index, error)
	// GetIndex returns the index of the region, NotFound when it was deleted.
	GetIndex(ctx context.Context) (*Index, error)
	ListIndexes(ctx context.Context) ([]Index, error)
	// DeleteIndex deletes an index with every view of its region, and returns
	// it with the time of the delete.
	DeleteIndex(ctx context.Context, arn string) (index *Index, deletedAt time.Time, err error)
}

// IndexTypeLocal is the type of an index that catalogs only its own region.
const IndexTypeLocal = "LOCAL"

// Index is a region's resource catalog.
type Index struct {
	ARN       string            `json:"arn"`
	Region    string            `json:"region"`
	Type      string            `json:"type"`
	Tags      map[string]string `json:"tags,omitempty"`
	CreatedAt time.Time         `json:"createdAt"`
}
