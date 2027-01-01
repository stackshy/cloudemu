package driver

import (
	"context"
	"time"
)

// Indexes manages the index of the region.
type Indexes interface {
	// CreateIndex creates the index of the region, with tags when given. A
	// region starts with an index of its own, which the first call takes over;
	// a second one is AlreadyExists. IndexCreator also takes a client token.
	CreateIndex(ctx context.Context, tags map[string]string) (*Index, error)
	// GetIndex returns the index of the region, NotFound when it was deleted.
	GetIndex(ctx context.Context) (*Index, error)
	// ListIndexes returns the indexes of the account in every region, ordered
	// by region. IndexPager has the filters and pages of the API operation.
	ListIndexes(ctx context.Context) ([]Index, error)
	// UpdateIndexType makes the index of the region the AGGREGATOR of the
	// account or a LOCAL one again. A second aggregator is AlreadyExists.
	UpdateIndexType(ctx context.Context, arn, indexType string) (*Index, error)
	// DeleteIndex deletes an index with every view of its region, and returns
	// it with the time of the delete.
	DeleteIndex(ctx context.Context, arn string) (index *Index, deletedAt time.Time, err error)
	// ListIndexesForMembers lists the indexes of member accounts of an
	// organization. Without one it is PermissionDenied with
	// ReasonNotAdministrator.
	ListIndexesForMembers(ctx context.Context, in ListMemberIndexesInput) (indexes []Index, nextToken string, err error)
}

// IndexCreator is an OPTIONAL capability, discovered by type assertion: it
// creates an index with every member of the API operation.
type IndexCreator interface {
	// CreateIndexWithOptions is CreateIndex. Repeating a call with its client
	// token and tags returns the index it created.
	CreateIndexWithOptions(ctx context.Context, in CreateIndexInput) (*Index, error)
}

// IndexPager is an OPTIONAL capability, discovered by type assertion: the index
// list with the filters and pages of the API operation.
type IndexPager interface {
	ListIndexesPage(ctx context.Context, in ListIndexesInput) (indexes []Index, nextToken string, err error)
}

// Index types.
const (
	// IndexTypeLocal is the type of an index that catalogs only its own region.
	IndexTypeLocal = "LOCAL"
	// IndexTypeAggregator is the type of the index that catalogs every region.
	IndexTypeAggregator = "AGGREGATOR"
)

// Index states.
const (
	IndexStateCreating = "CREATING"
	IndexStateActive   = "ACTIVE"
	IndexStateUpdating = "UPDATING"
	IndexStateDeleting = "DELETING"
)

// Index is a region's resource catalog.
type Index struct {
	ARN       string            `json:"arn"`
	Region    string            `json:"region"`
	Type      string            `json:"type"`
	State     string            `json:"state,omitempty"`
	Tags      map[string]string `json:"tags,omitempty"`
	CreatedAt time.Time         `json:"createdAt"`
	UpdatedAt time.Time         `json:"updatedAt,omitzero"`

	// ReplicatingFrom lists the regions an AGGREGATOR index receives;
	// ReplicatingTo names the region of the aggregator a LOCAL index feeds.
	ReplicatingFrom []string `json:"replicatingFrom,omitempty"`
	ReplicatingTo   []string `json:"replicatingTo,omitempty"`
}

// CreateIndexInput is a new index. An empty ClientToken means none was sent.
type CreateIndexInput struct {
	ClientToken string
	Tags        map[string]string
}

// ListIndexesInput filters a list of indexes. An empty field does not filter.
type ListIndexesInput struct {
	Page
	Regions []string
	Type    string
}

// ListMemberIndexesInput names the member accounts whose indexes to list.
type ListMemberIndexesInput struct {
	Page
	AccountIDs []string
}
