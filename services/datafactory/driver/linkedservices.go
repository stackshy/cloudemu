//nolint:dupl // same child CRUD shape as other Data Factory child resources, distinct resource type.
package driver

import "context"

// LinkedService is a Microsoft.DataFactory/factories/linkedservices child resource.
type LinkedService struct {
	ID            string
	Name          string
	FactoryName   string
	Subscription  string
	ResourceGroup string
	Properties    map[string]any
	ETag          string
}

// LinkedServiceConfig is the CreateOrUpdate (PUT) input for a linked service.
type LinkedServiceConfig struct {
	Subscription  string
	ResourceGroup string
	FactoryName   string
	Name          string
	IfMatch       string
	Properties    map[string]any
}

// LinkedServices manages the linked services of a Data Factory.
type LinkedServices interface {
	// CreateOrUpdateLinkedService creates or replaces a linked service under an existing factory.
	CreateOrUpdateLinkedService(ctx context.Context, cfg LinkedServiceConfig) (*LinkedService, error)
	// GetLinkedService returns one linked service and reports whether If-None-Match matched.
	GetLinkedService(
		ctx context.Context, resourceGroup, factoryName, name, ifNoneMatch string,
	) (ls *LinkedService, notModified bool, err error)
	// DeleteLinkedService removes a linked service and reports whether it existed.
	DeleteLinkedService(ctx context.Context, resourceGroup, factoryName, name string) (bool, error)
	// ListLinkedServicesByFactory lists the linked services of a factory, ordered by ID.
	ListLinkedServicesByFactory(ctx context.Context, resourceGroup, factoryName string) ([]LinkedService, error)
}
