package driver

import "context"

// GCSRetention is the retention policy of a bucket.
type GCSRetention interface {
	SetBucketRetentionPolicyGCS(ctx context.Context, bucket string, periodSeconds int64) error
	LockBucketRetentionPolicyGCS(ctx context.Context, bucket string) error
	BucketRetentionPolicyGCS(ctx context.Context, bucket string) (*GCSRetentionPolicy, error)
}
