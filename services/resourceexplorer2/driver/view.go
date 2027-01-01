package driver

import (
	"context"
	"time"
)

// Views manages the views of the region. An unknown view ARN is NotFound.
type Views interface {
	// CreateView saves a view. A name is taken once per region
	// (AlreadyExists).
	CreateView(ctx context.Context, in ViewInput) (*View, error)
	GetView(ctx context.Context, arn string) (*View, error)
	// BatchGetView returns the views that exist, and an entry in failed for
	// each ARN that names none.
	BatchGetView(ctx context.Context, arns []string) (views []View, failed []ViewError, err error)
	// ListViews returns the ARNs of the views, sorted. ViewPager has the pages
	// of the API operation.
	ListViews(ctx context.Context) ([]string, error)
	UpdateView(ctx context.Context, arn string, in ViewUpdate) (*View, error)
	// DeleteView deletes a view. Deleting the default view leaves the region
	// without one.
	DeleteView(ctx context.Context, arn string) error

	// GetDefaultView returns the ARN of the default view, "" when the region
	// has none.
	GetDefaultView(ctx context.Context) (string, error)
	// AssociateDefaultView makes a view the default of the region.
	AssociateDefaultView(ctx context.Context, arn string) error
	DisassociateDefaultView(ctx context.Context) error
}

// ViewPager is an OPTIONAL capability, discovered by type assertion: the view
// list with the pages of the API operation.
type ViewPager interface {
	// ListViewsPage returns one page of ListViews.
	ListViewsPage(ctx context.Context, page Page) (arns []string, nextToken string, err error)
}

// PropertyTags is the one property a view can include.
const PropertyTags = "tags"

// View is a saved search filter.
type View struct {
	ARN         string            `json:"arn"`
	Name        string            `json:"name"`
	Owner       string            `json:"owner,omitempty"`
	Scope       string            `json:"scope,omitempty"`
	QueryString string            `json:"queryString,omitempty"`
	Included    []string          `json:"included,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
}

// ViewInput is a new view. Included names the resource properties a search
// through the view returns.
type ViewInput struct {
	Name        string
	QueryString string
	Included    []string
	Tags        map[string]string
	// Options holds the members few callers set. Nil sets none.
	Options *ViewOptions
}

// ViewOptions are the optional members of a new view. A nil field means the
// request had none.
type ViewOptions struct {
	// ClientToken makes a repeated call return the view the first one created.
	ClientToken *string
	// Scope is the root ARN of the account, organizational unit or organization
	// the view searches. The default is the account.
	Scope *string
}

// ViewUpdate changes a view. A nil field stays as it is.
type ViewUpdate struct {
	QueryString *string
	Included    *[]string
}

// ViewError is one view BatchGetView could not return.
type ViewError struct {
	ViewARN string
	Message string
}
