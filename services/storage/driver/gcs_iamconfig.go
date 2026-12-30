package driver

import "context"

// GCSIAMConfig is the uniform bucket-level access and the public access prevention
// of a bucket.
type GCSIAMConfig interface {
	SetBucketIAMConfigGCS(ctx context.Context, bucket string, ublaEnabled *bool, publicAccessPrevention string) error
	BucketIAMConfigGCS(ctx context.Context, bucket string) (enabled bool, lockedTime, publicAccessPrevention string, err error)
}
