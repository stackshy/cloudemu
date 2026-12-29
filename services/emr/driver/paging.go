package driver

import "context"

// ListPager is an OPTIONAL capability, discovered by type assertion: the lists
// of EMR that also exist without pages. marker is empty for the first page and
// otherwise the one the page before returned. The returned marker is empty on
// the last page. A marker still works when its entry has been deleted.
type ListPager interface {
	ListClustersPage(ctx context.Context, f ClusterFilter, marker string) ([]*Cluster, string, error)
	ListStepsPage(ctx context.Context, clusterID string, f StepFilter, marker string) ([]*Step, string, error)
	ListInstanceGroupsPage(ctx context.Context, clusterID, marker string) ([]*InstanceGroup, string, error)
	ListInstancesPage(ctx context.Context, clusterID string, f InstanceFilter, marker string) ([]*Instance, string, error)
	ListSecurityConfigurationsPage(ctx context.Context, marker string) ([]SecurityConfigurationSummary, string, error)
}
