package driver

import (
	"context"
	"time"
)

// DetailedMetricLister is an OPTIONAL capability, discovered by type assertion:
// AWS CloudWatch lists every metric with its namespace and dimensions.
type DetailedMetricLister interface {
	ListMetricsDetailed(ctx context.Context) ([]MetricIdentifier, error)
}

// ActiveMetricLister is an OPTIONAL capability, discovered by type assertion:
// AWS CloudWatch lists the metrics that got data within a recent span.
type ActiveMetricLister interface {
	ListMetricsActive(ctx context.Context, within time.Duration) ([]MetricIdentifier, error)
}

// RecentMetricLister is an OPTIONAL capability, discovered by type assertion:
// AWS CloudWatch ListMetrics hides the metrics without recent data.
type RecentMetricLister interface {
	// ListRecentMetrics lists the metrics that got data in the last two weeks,
	// or in the last three hours when recentlyActive is PT3H, its only value.
	ListRecentMetrics(ctx context.Context, recentlyActive string) ([]MetricIdentifier, error)
}
