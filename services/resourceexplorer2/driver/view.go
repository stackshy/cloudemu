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
	// ListViews returns the ARNs of the views, sorted.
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

// View is a saved search filter.
type View struct {
	ARN         string            `json:"arn"`
	Name        string            `json:"name"`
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
}

// ViewUpdate changes a view. A nil field stays as it is.
type ViewUpdate struct {
	QueryString *string
	Included    *[]string
}
