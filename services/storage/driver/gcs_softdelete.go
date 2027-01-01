package driver

import "context"

// GCSSoftDelete is the soft delete policy of a bucket, and reading and restoring
// what was deleted under it.
type GCSSoftDelete interface {
	SetBucketSoftDeletePolicyGCS(ctx context.Context, bucket string, seconds int64) error
	BucketSoftDeletePolicyGCS(ctx context.Context, bucket string) (seconds int64, effective string, err error)
	ListSoftDeletedGCS(ctx context.Context, bucket string, opts *ListOptions) (*ListResult, error)
	HeadSoftDeletedGCS(ctx context.Context, bucket, key string, generation int64) (*ObjectInfo, error)
	RestoreObjectGCS(
		ctx context.Context, bucket, key string, generation int64, pre GCSPrecondition,
	) (*ObjectInfo, error)
}
