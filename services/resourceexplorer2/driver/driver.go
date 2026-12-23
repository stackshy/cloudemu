// Package driver defines the interface and types for the AWS Resource Explorer 2
// API: per-Region indexes, views (saved filters), search over the cross-service
// inventory, and the multi-Region setup tasks.
package driver

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// Index types.
const (
	IndexTypeLocal      = "LOCAL"
	IndexTypeAggregator = "AGGREGATOR"
)

// Index states.
const (
	IndexStateCreating = "CREATING"
	IndexStateActive   = "ACTIVE"
	IndexStateUpdating = "UPDATING"
	IndexStateDeleting = "DELETING"
)

// Setup operation statuses, reported per Region.
const (
	StatusSucceeded  = "SUCCEEDED"
	StatusFailed     = "FAILED"
	StatusInProgress = "IN_PROGRESS"
	StatusSkipped    = "SKIPPED"
)

// PropertyTags is the one optional property a view can include.
const PropertyTags = "tags"

// Inventory is the resource catalog searches run over. A single-Region
// *resourcediscovery.Engine satisfies it, and so does an aggregator that fans
// out over every live Region's engine.
type Inventory interface {
	List(ctx context.Context, q resourcediscovery.Query) ([]resourcediscovery.Resource, error)
}

// Page is the pagination cursor shared by the list operations. A nil
// MaxResults asks for the operation's default page size.
type Page struct {
	NextToken  string
	MaxResults *int32
}

// Index is one Region's index.
type Index struct {
	ARN           string            `json:"arn"`
	Region        string            `json:"region"`
	Type          string            `json:"type"`
	State         string            `json:"state"`
	Tags          map[string]string `json:"tags,omitempty"`
	CreatedAt     time.Time         `json:"createdAt"`
	LastUpdatedAt time.Time         `json:"lastUpdatedAt"`

	// ReplicatingFrom lists the Regions an AGGREGATOR index receives;
	// ReplicatingTo names the aggregator Region a LOCAL index feeds.
	ReplicatingFrom []string `json:"replicatingFrom,omitempty"`
	ReplicatingTo   []string `json:"replicatingTo,omitempty"`
}

// CreateIndexInput configures CreateIndex.
type CreateIndexInput struct {
	ClientToken string
	Tags        map[string]string
}

// ListIndexesInput filters ListIndexes. Empty fields do not filter.
type ListIndexesInput struct {
	Page
	Regions []string
	Type    string
}

// View is a saved filter that searches run through.
type View struct {
	ARN                string            `json:"arn"`
	Name               string            `json:"name"`
	Owner              string            `json:"owner"`
	Scope              string            `json:"scope"`
	FilterString       string            `json:"filterString,omitempty"`
	IncludedProperties []string          `json:"includedProperties,omitempty"`
	Tags               map[string]string `json:"tags,omitempty"`
	LastUpdatedAt      time.Time         `json:"lastUpdatedAt"`
}

// CreateViewInput configures CreateView. A nil ClientToken means none was sent.
type CreateViewInput struct {
	Name               string
	ClientToken        *string
	Scope              *string
	FilterString       string
	IncludedProperties []string
	Tags               map[string]string
}

// UpdateViewInput changes a view. A nil field is left as it is.
type UpdateViewInput struct {
	ARN                string
	FilterString       *string
	IncludedProperties *[]string
}

// ViewError reports one view BatchGetView could not return.
type ViewError struct {
	ViewARN string
	Message string
}

// SearchInput is a Search or ListResources request. An empty ViewARN selects
// the Region's default view.
type SearchInput struct {
	Page
	Query   string
	ViewARN string
}

// Resource is one search hit. Tags is set only when the view includes them.
type Resource struct {
	ARN             string
	OwningAccountID string
	Region          string
	ResourceType    string
	Service         string
	LastReportedAt  time.Time
	Tags            map[string]string
}

// SearchOutput is a page of search hits. Total and Complete describe the whole
// result set, not the page.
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

// OrgConfiguration is the account's multi-account search configuration.
type OrgConfiguration struct {
	AWSServiceAccessStatus string
	ServiceLinkedRole      string
}

// CreateSetupInput configures CreateResourceExplorerSetup.
type CreateSetupInput struct {
	Regions           []string
	AggregatorRegions []string
	ViewName          string
}

// DeleteSetupInput configures DeleteResourceExplorerSetup.
type DeleteSetupInput struct {
	Regions    []string
	AllRegions bool
}

// SetupStep is the outcome of a setup task's index or view step in one Region.
type SetupStep struct {
	Status       string `json:"status"`
	ErrorCode    string `json:"errorCode,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

// RegionStatus is a setup task's outcome in one Region.
type RegionStatus struct {
	Region    string    `json:"region"`
	IndexStep SetupStep `json:"indexStep"`
	Index     *Index    `json:"index,omitempty"`
	ViewStep  SetupStep `json:"viewStep"`
	View      *View     `json:"view,omitempty"`
}

// ResourceExplorer2 is the Resource Explorer 2 API as seen from one Region.
type ResourceExplorer2 interface {
	CreateIndex(ctx context.Context, in CreateIndexInput) (*Index, error)
	GetIndex(ctx context.Context) (*Index, error)
	DeleteIndex(ctx context.Context, arn string) (*Index, error)
	UpdateIndexType(ctx context.Context, arn, indexType string) (*Index, error)
	ListIndexes(ctx context.Context, in ListIndexesInput) (indexes []Index, nextToken string, err error)
	ListIndexesForMembers(ctx context.Context, accountIDs []string, page Page) (indexes []Index, nextToken string, err error)

	CreateView(ctx context.Context, in CreateViewInput) (*View, error)
	GetView(ctx context.Context, arn string) (*View, error)
	BatchGetView(ctx context.Context, arns []string) ([]View, []ViewError, error)
	ListViews(ctx context.Context, page Page) (arns []string, nextToken string, err error)
	UpdateView(ctx context.Context, in UpdateViewInput) (*View, error)
	DeleteView(ctx context.Context, arn string) error
	AssociateDefaultView(ctx context.Context, arn string) error
	DisassociateDefaultView(ctx context.Context) error
	GetDefaultView(ctx context.Context) (string, error)

	Search(ctx context.Context, in SearchInput) (*SearchOutput, error)
	ListResources(ctx context.Context, in SearchInput) (*SearchOutput, error)
	ListSupportedResourceTypes(ctx context.Context, page Page) (types []SupportedResourceType, nextToken string, err error)

	TagResource(ctx context.Context, arn string, tags map[string]string) error
	UntagResource(ctx context.Context, arn string, keys []string) error
	ListTagsForResource(ctx context.Context, arn string) (map[string]string, error)

	CreateResourceExplorerSetup(ctx context.Context, in CreateSetupInput) (taskID string, err error)
	DeleteResourceExplorerSetup(ctx context.Context, in DeleteSetupInput) (taskID string, err error)
	GetResourceExplorerSetup(ctx context.Context, taskID string, page Page) (regions []RegionStatus, nextToken string, err error)

	GetAccountLevelServiceConfiguration(ctx context.Context) (*OrgConfiguration, error)
	GetServiceIndex(ctx context.Context) (*Index, error)
	ListServiceIndexes(ctx context.Context, regions []string, page Page) (indexes []Index, nextToken string, err error)
	GetServiceView(ctx context.Context, arn string) (*View, error)
	ListServiceViews(ctx context.Context, page Page) (arns []string, nextToken string, err error)
	GetManagedView(ctx context.Context, arn string) (*View, error)
	ListManagedViews(ctx context.Context, servicePrincipal *string, page Page) (arns []string, nextToken string, err error)
	ListStreamingAccessForServices(ctx context.Context, page Page) (services []string, nextToken string, err error)
}
