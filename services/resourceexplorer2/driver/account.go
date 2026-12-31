package driver

import "context"

// AccountServices reads what an organization and other AWS services set up in
// the account: multi-account search, and the views and streams services manage.
type AccountServices interface {
	GetAccountLevelServiceConfiguration(ctx context.Context) (*OrgConfiguration, error)
	// GetServiceIndex returns the index services use, the one of the region.
	GetServiceIndex(ctx context.Context) (*Index, error)
	ListServiceIndexes(ctx context.Context, in ListServiceIndexesInput) (indexes []Index, nextToken string, err error)
	GetServiceView(ctx context.Context, arn string) (*View, error)
	ListServiceViews(ctx context.Context, page Page) (arns []string, nextToken string, err error)
	GetManagedView(ctx context.Context, arn string) (*View, error)
	ListManagedViews(ctx context.Context, in ListManagedViewsInput) (arns []string, nextToken string, err error)
	ListStreamingAccessForServices(ctx context.Context, page Page) (services []string, nextToken string, err error)
}

// OrgConfiguration is the multi-account search configuration of the account.
type OrgConfiguration struct {
	AWSServiceAccessStatus string
	ServiceLinkedRole      string
}

// ListServiceIndexesInput filters by region. An empty list does not filter.
type ListServiceIndexesInput struct {
	Page
	Regions []string
}

// ListManagedViewsInput filters by the service that manages a view. Nil does
// not filter.
type ListManagedViewsInput struct {
	Page
	ServicePrincipal *string
}
