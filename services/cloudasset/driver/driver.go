// Package driver defines the Cloud Asset Inventory operations that keep state:
// asset feeds and exports. Asset search, list and history read the other
// services through services/resourcediscovery and keep none. It is GCP-only.
// The types carry the JSON names of the cloudasset v1 API.
package driver

import (
	"context"
	"time"
)

// CloudAsset is the Cloud Asset Inventory backend. A parent is
// "projects/{p}", "folders/{f}" or "organizations/{o}".
//
//cloudemu:primary
type CloudAsset interface {
	// CreateFeed stores feed under its Name ("{parent}/feeds/{id}").
	CreateFeed(ctx context.Context, feed *Feed) (*Feed, error)
	GetFeed(ctx context.Context, name string) (*Feed, error)
	// ListFeeds returns the feeds of parent sorted by name.
	ListFeeds(ctx context.Context, parent string) ([]Feed, error)
	// UpdateFeed sets the fields of patch that are set.
	UpdateFeed(ctx context.Context, name string, patch *FeedPatch) (*Feed, error)
	DeleteFeed(ctx context.Context, name string) error

	// ExportAssets returns the assets that match the request. CloudEmu writes
	// no file or table: the result carries the assets instead.
	ExportAssets(ctx context.Context, req *ExportRequest) (*ExportResult, error)
}

const (
	// OperationService is the Service of a Cloud Asset operation record.
	OperationService = "cloudasset"

	// ExportOperationPrefix starts the id of every export operation. Other
	// services poll operations below a project too, so the prefix tells whose
	// one is.
	ExportOperationPrefix = "cloudemu-export-"
)

// Feed is one asset feed.
type Feed struct {
	Name             string            `json:"name"`
	AssetNames       []string          `json:"assetNames,omitempty"`
	AssetTypes       []string          `json:"assetTypes,omitempty"`
	ContentType      string            `json:"contentType,omitempty"`
	Labels           map[string]string `json:"labels,omitempty"`
	FeedOutputConfig map[string]any    `json:"feedOutputConfig,omitempty"` //clonegen:tree
	Condition        map[string]any    `json:"condition,omitempty"`        //clonegen:tree
}

// FeedPatch changes a feed. A nil field is left as it is; an empty one clears
// the value.
type FeedPatch struct {
	AssetNames       []string
	AssetTypes       []string
	ContentType      *string
	Labels           map[string]string
	FeedOutputConfig map[string]any
	Condition        map[string]any
}

// ExportRequest selects the assets of an export and names its destination.
type ExportRequest struct {
	// Parent is the exported scope, the provider's project when empty.
	Parent string
	Filter AssetFilter
	// OutputConfig is the destination the result reports.
	OutputConfig *OutputConfig
}

// AssetFilter narrows an export. An empty field matches every asset.
type AssetFilter struct {
	Services []string
	Type     string
	Types    []string
	Region   string
	Labels   map[string]string
	// MatchNone is a filter that contradicts itself and matches no asset.
	MatchNone bool
}

// ExportResult is a finished export.
type ExportResult struct {
	ReadTime     time.Time     `json:"readTime"`
	OutputConfig *OutputConfig `json:"outputConfig,omitempty"`
	Assets       []Asset       `json:"assets,omitempty"`
}

// Asset is one exported resource. Service and Type are those of the portable
// inventory, such as "storage" and "bucket".
type Asset struct {
	Service string            `json:"service"`
	Type    string            `json:"type"`
	ID      string            `json:"id"`
	Path    string            `json:"path"`
	Region  string            `json:"region,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
}

// OutputConfig is the destination of an export.
type OutputConfig struct {
	GCSDestination      *GCSDestination      `json:"gcsDestination,omitempty"`
	BigQueryDestination *BigQueryDestination `json:"bigqueryDestination,omitempty"`
}

// GCSDestination is one Cloud Storage object, or a prefix that gets one object
// per asset type.
type GCSDestination struct {
	URI       string `json:"uri,omitempty"`
	URIPrefix string `json:"uriPrefix,omitempty"`
}

// BigQueryDestination is a BigQuery table, or one table per asset type.
type BigQueryDestination struct {
	Dataset                    string         `json:"dataset,omitempty"`
	Table                      string         `json:"table,omitempty"`
	Force                      bool           `json:"force,omitempty"`
	PartitionSpec              *PartitionSpec `json:"partitionSpec,omitempty"`
	SeparateTablesPerAssetType bool           `json:"separateTablesPerAssetType,omitempty"`
}

// PartitionSpec is the partitioning of the BigQuery tables of an export.
type PartitionSpec struct {
	PartitionKey string `json:"partitionKey,omitempty"`
}
