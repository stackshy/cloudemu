package driver

import "context"

// FilteredDescriber is an OPTIONAL capability, discovered by type assertion: the
// Describe calls of AWS EC2 with filters. Each resource type has its own filters,
// and another one is InvalidArgument.
type FilteredDescriber interface {
	DescribeVolumesFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]VolumeInfo, error)
	DescribeSnapshotsFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]SnapshotInfo, error)
	DescribeImagesFiltered(ctx context.Context, ids []string, filters []DescribeFilter) ([]ImageInfo, error)
}
