package driver

import "context"

// RecentMetricLister is an OPTIONAL capability, discovered by type assertion:
// AWS CloudWatch ListMetrics hides the metrics without recent data.
type RecentMetricLister interface {
	// ListRecentMetrics lists the metrics that got data in the last two weeks,
	// or in the last three hours when recentlyActive is PT3H, its only value.
	ListRecentMetrics(ctx context.Context, recentlyActive string) ([]MetricIdentifier, error)
}
