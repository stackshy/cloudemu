package emr

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

var _ driver.ListPager = (*Mock)(nil)

const (
	// pageSize is how many entries EMR's list operations return per page.
	pageSize = 50
	// instancesPageSize is the documented maximum of ListInstances.
	instancesPageSize = 2000
	// maxReleaseLabels is the largest, and default, ListReleaseLabels page.
	maxReleaseLabels = 100
)

// listPage returns the entries after marker and the marker of the page that
// follows. A marker holds the position of the last entry returned, so entries
// added or deleted in the meantime are neither repeated nor skipped. IDs come
// from one counter and have a fixed width, so their order is that of creation.
func listPage[T any](
	items []T, pos func(T) []string, order func(a, b []string) int, marker string, size int,
) (page []T, next string, err error) {
	page, next, err = pagination.SortedPage(items, pos, order, marker, size)
	if err != nil {
		return nil, "", cerrors.Newf(cerrors.InvalidArgument, "Marker '%s' is not valid.", marker)
	}

	if page == nil {
		page = []T{}
	}

	return page, next, nil
}

// ListClustersPage is ListClusters, a page at a time.
//
//cloudemu:name ListClusters
func (s *Mock) ListClustersPage(ctx context.Context, f driver.ClusterFilter, marker string) ([]*driver.Cluster, string, error) {
	clusters, err := s.ListClusters(ctx, f)
	if err != nil {
		return nil, "", err
	}

	return listPage(clusters, func(c *driver.Cluster) []string { return []string{c.ID} }, pagination.Descending, marker, pageSize)
}

// ListStepsPage is ListSteps, a page at a time.
//
//cloudemu:name ListSteps
func (s *Mock) ListStepsPage(
	ctx context.Context, clusterID string, f driver.StepFilter, marker string,
) ([]*driver.Step, string, error) {
	steps, err := s.ListSteps(ctx, clusterID, f)
	if err != nil {
		return nil, "", err
	}

	return listPage(steps, func(st *driver.Step) []string { return []string{st.ID} }, pagination.Descending, marker, pageSize)
}

// ListInstanceGroupsPage is ListInstanceGroups, a page at a time.
//
//cloudemu:name ListInstanceGroups
func (s *Mock) ListInstanceGroupsPage(ctx context.Context, clusterID, marker string) ([]*driver.InstanceGroup, string, error) {
	groups, err := s.ListInstanceGroups(ctx, clusterID)
	if err != nil {
		return nil, "", err
	}

	return listPage(groups, func(g *driver.InstanceGroup) []string { return []string{g.ID} }, pagination.Ascending, marker, pageSize)
}

// ListInstancesPage is ListInstances, a page at a time: the nodes of one group
// or fleet after those of the other.
//
//cloudemu:name ListInstances
func (s *Mock) ListInstancesPage(
	ctx context.Context, clusterID string, f driver.InstanceFilter, marker string,
) ([]*driver.Instance, string, error) {
	instances, err := s.ListInstances(ctx, clusterID, f)
	if err != nil {
		return nil, "", err
	}

	return listPage(instances, func(i *driver.Instance) []string { return []string{i.GroupID, i.FleetID, i.ID} },
		pagination.Ascending, marker, instancesPageSize)
}

// ListSecurityConfigurationsPage is ListSecurityConfigurations, a page at a time.
// Configurations created at the same instant are ordered by name.
//
//cloudemu:name ListSecurityConfigurations
func (s *Mock) ListSecurityConfigurationsPage(
	ctx context.Context, marker string,
) ([]driver.SecurityConfigurationSummary, string, error) {
	configs, err := s.ListSecurityConfigurations(ctx)
	if err != nil {
		return nil, "", err
	}

	return listPage(configs, func(c driver.SecurityConfigurationSummary) []string {
		return []string{pagination.IntPosition(c.Created.UnixNano()), c.Name}
	}, pagination.Descending, marker, pageSize)
}
