package driver

import "context"

// BigDataPools manages the Spark pools of a workspace.
type BigDataPools interface {
	// CreateOrUpdateBigDataPool creates or replaces a Spark pool.
	CreateOrUpdateBigDataPool(ctx context.Context, ws WorkspaceRef, name string, in *BigDataPoolInput) (*BigDataPool, error)
	// GetBigDataPool returns one Spark pool.
	GetBigDataPool(ctx context.Context, ws WorkspaceRef, name string) (*BigDataPool, error)
	// DeleteBigDataPool deletes a Spark pool.
	DeleteBigDataPool(ctx context.Context, ws WorkspaceRef, name string) (existed bool, err error)
	// ListBigDataPools returns the Spark pools of a workspace, ordered by name.
	ListBigDataPools(ctx context.Context, ws WorkspaceRef) ([]BigDataPool, error)
}

// BigDataPoolInput is the settable part of a Spark pool.
type BigDataPoolInput struct {
	Location string
	Tags     map[string]string
	Settings BigDataPoolSettings
}

// BigDataPoolSettings holds the size and version of a Spark pool.
type BigDataPoolSettings struct {
	NodeCount      *int32     `json:"nodeCount,omitempty"`
	NodeSize       string     `json:"nodeSize,omitempty"`
	NodeSizeFamily string     `json:"nodeSizeFamily,omitempty"`
	AutoScale      *AutoScale `json:"autoScale,omitempty"`
	AutoPause      *AutoPause `json:"autoPause,omitempty"`
	SparkVersion   string     `json:"sparkVersion,omitempty"`
}

// AutoScale is the range a Spark pool scales in.
type AutoScale struct {
	Enabled      *bool  `json:"enabled,omitempty"`
	MinNodeCount *int32 `json:"minNodeCount,omitempty"`
	MaxNodeCount *int32 `json:"maxNodeCount,omitempty"`
}

// AutoPause is the idle time after which a Spark pool pauses.
type AutoPause struct {
	Enabled        *bool  `json:"enabled,omitempty"`
	DelayInMinutes *int32 `json:"delayInMinutes,omitempty"`
}

// BigDataPool is a Spark pool.
type BigDataPool struct {
	ID                string              `json:"id"`
	Name              string              `json:"name"`
	Location          string              `json:"location"`
	Tags              map[string]string   `json:"tags,omitempty"`
	Settings          BigDataPoolSettings `json:"settings"`
	ProvisioningState string              `json:"provisioningState"`
}
