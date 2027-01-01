package driver

import "context"

// MetricDefinition is one platform metric a cloud defines for a resource type,
// whether or not data exists.
type MetricDefinition struct {
	Name               string
	Unit               string
	PrimaryAggregation string
}

// MetricDefinitionLister is an OPTIONAL capability, discovered by type
// assertion on a Monitoring backend that knows the platform metrics of a
// namespace. Only Azure Monitor lists them apart from the stored data.
type MetricDefinitionLister interface {
	// ListMetricDefinitions returns the platform metrics of namespace (a
	// resource type such as Microsoft.Cache/redis), or none for an unknown one.
	ListMetricDefinitions(ctx context.Context, namespace string) ([]MetricDefinition, error)
}
