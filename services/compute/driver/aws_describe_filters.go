package driver

import "context"

// DescribeFilterer is an OPTIONAL capability, discovered by type assertion: AWS
// EC2 defines per resource type which filters its Describe call takes and what
// they match. A resource is a *VolumeInfo, a *SnapshotInfo or an *ImageInfo.
type DescribeFilterer interface {
	// CheckDescribeFilters refuses a filter the type of resource does not have.
	CheckDescribeFilters(ctx context.Context, resource any, filters []DescribeFilter) error
	// MatchDescribeFilters reports whether resource satisfies every filter.
	MatchDescribeFilters(ctx context.Context, resource any, filters []DescribeFilter) bool
}
