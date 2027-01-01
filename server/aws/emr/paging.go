package emr

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// The lists below have a form with pages in driver.ListPager. A driver without
// it answers with everything on one page.

type markerInput struct {
	Marker *string `json:"Marker"`
}

func (h *Handler) clustersPage(ctx context.Context, f clusterFilter, marker string) (clusters []*cluster, next string, err error) {
	if p, ok := h.store.(driver.ListPager); ok {
		return p.ListClustersPage(ctx, f, marker)
	}

	all, err := h.store.ListClusters(ctx, f)

	return all, "", err
}

func (h *Handler) stepsPage(
	ctx context.Context, clusterID string, f stepFilter, marker string,
) (steps []*step, next string, err error) {
	if p, ok := h.store.(driver.ListPager); ok {
		return p.ListStepsPage(ctx, clusterID, f, marker)
	}

	all, err := h.store.ListSteps(ctx, clusterID, f)

	return all, "", err
}

func (h *Handler) instanceGroupsPage(
	ctx context.Context, clusterID, marker string,
) (groups []*instanceGroup, next string, err error) {
	if p, ok := h.store.(driver.ListPager); ok {
		return p.ListInstanceGroupsPage(ctx, clusterID, marker)
	}

	all, err := h.store.ListInstanceGroups(ctx, clusterID)

	return all, "", err
}

func (h *Handler) instancesPage(
	ctx context.Context, clusterID string, f instanceFilter, marker string,
) (instances []*instance, next string, err error) {
	if p, ok := h.store.(driver.ListPager); ok {
		return p.ListInstancesPage(ctx, clusterID, f, marker)
	}

	all, err := h.store.ListInstances(ctx, clusterID, f)

	return all, "", err
}

func (h *Handler) securityConfigurationsPage(
	ctx context.Context, marker string,
) (configs []securityConfigurationSummaryWire, next string, err error) {
	if p, ok := h.store.(driver.ListPager); ok {
		return p.ListSecurityConfigurationsPage(ctx, marker)
	}

	all, err := h.store.ListSecurityConfigurations(ctx)

	return all, "", err
}
