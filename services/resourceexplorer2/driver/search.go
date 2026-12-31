package driver

import (
	"context"
	"time"
)

// Searches finds resources. The LOCAL index of a region holds the resources of
// that region and the global ones; an AGGREGATOR index, and the index a region
// starts with, hold those of every region that has an index. A region without
// an index is PermissionDenied with ReasonNoIndex.
type Searches interface {
	// Search returns the resources that match both the view and the query, best
	// match first, at most 1,000 over all pages.
	Search(ctx context.Context, in SearchInput) (*SearchOutput, error)
	// ListResources returns every resource that matches both the view and the
	// filter, which cannot hold free-form text.
	ListResources(ctx context.Context, in ListResourcesInput) (*SearchOutput, error)
	// ListSupportedResourceTypes lists the resource types AWS documents as
	// searchable.
	ListSupportedResourceTypes(ctx context.Context, page Page) (types []SupportedResourceType, nextToken string, err error)
}

// SearchInput is a search. QueryString is required and may be empty, which
// matches everything. An empty ViewARN selects the default view of the region.
type SearchInput struct {
	Page
	QueryString *string
	ViewARN     string
}

// ListResourcesInput is SearchInput with an optional filter for the query.
type ListResourcesInput struct {
	Page
	FilterString string
	ViewARN      string
}

// Resource is one resource a search found. Tags is set only when the view
// includes them.
type Resource struct {
	ARN             string
	OwningAccountID string
	Region          string
	ResourceType    string
	Service         string
	LastReportedAt  time.Time
	Tags            map[string]string
}

// SearchOutput is a page of resources. Total and Complete describe the whole
// result, not the page.
type SearchOutput struct {
	Resources []Resource
	Total     int
	Complete  bool
	ViewARN   string
	NextToken string
}

// SupportedResourceType is a resource type Resource Explorer can index.
type SupportedResourceType struct {
	Service      string
	ResourceType string
}
