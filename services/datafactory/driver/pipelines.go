//nolint:dupl // same child CRUD shape as other Data Factory child resources, distinct resource type.
package driver

import "context"

// Pipeline is a Microsoft.DataFactory/factories/pipelines child resource.
type Pipeline struct {
	ID            string
	Name          string
	FactoryName   string
	Subscription  string
	ResourceGroup string
	Properties    map[string]any
	ETag          string
}

// PipelineConfig is the CreateOrUpdate (PUT) input for a pipeline.
type PipelineConfig struct {
	Subscription  string
	ResourceGroup string
	FactoryName   string
	Name          string
	IfMatch       string
	Properties    map[string]any
}

// Pipelines manages the pipelines of a Data Factory.
type Pipelines interface {
	// CreateOrUpdatePipeline creates or replaces a pipeline under an existing factory.
	CreateOrUpdatePipeline(ctx context.Context, cfg PipelineConfig) (*Pipeline, error)
	// GetPipeline returns one pipeline and reports whether If-None-Match matched.
	GetPipeline(
		ctx context.Context, resourceGroup, factoryName, name, ifNoneMatch string,
	) (p *Pipeline, notModified bool, err error)
	// DeletePipeline removes a pipeline and reports whether it existed.
	DeletePipeline(ctx context.Context, resourceGroup, factoryName, name string) (bool, error)
	// ListPipelinesByFactory lists the pipelines of a factory, ordered by ID.
	ListPipelinesByFactory(ctx context.Context, resourceGroup, factoryName string) ([]Pipeline, error)
}
