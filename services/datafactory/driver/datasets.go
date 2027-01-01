//nolint:dupl // same child CRUD shape as other Data Factory child resources, distinct resource type.
package driver

import "context"

// Dataset is a Microsoft.DataFactory/factories/datasets child resource.
type Dataset struct {
	ID            string
	Name          string
	FactoryName   string
	Subscription  string
	ResourceGroup string
	Properties    map[string]any
	ETag          string
}

// DatasetConfig is the CreateOrUpdate (PUT) input for a dataset.
type DatasetConfig struct {
	Subscription  string
	ResourceGroup string
	FactoryName   string
	Name          string
	IfMatch       string
	Properties    map[string]any
}

// Datasets manages the datasets of a Data Factory.
type Datasets interface {
	// CreateOrUpdateDataset creates or replaces a dataset under an existing factory.
	CreateOrUpdateDataset(ctx context.Context, cfg DatasetConfig) (*Dataset, error)
	// GetDataset returns one dataset and reports whether If-None-Match matched.
	GetDataset(
		ctx context.Context, resourceGroup, factoryName, name, ifNoneMatch string,
	) (ds *Dataset, notModified bool, err error)
	// DeleteDataset removes a dataset and reports whether it existed.
	DeleteDataset(ctx context.Context, resourceGroup, factoryName, name string) (bool, error)
	// ListDatasetsByFactory lists the datasets of a factory, ordered by ID.
	ListDatasetsByFactory(ctx context.Context, resourceGroup, factoryName string) ([]Dataset, error)
}
