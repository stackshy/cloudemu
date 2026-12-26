package driver

import "context"

// BucketUsage is an optional capability: how many bytes a bucket stores, for
// cost estimates. Discovered by type assertion.
type BucketUsage interface {
	// StoredBytes returns the bytes the cloud bills for storage in bucket, per
	// storage class (Azure: access tier, OCI: storage tier). Noncurrent
	// versions and soft-deleted objects count, as they are billed; uncommitted
	// multipart parts do not. For Azure, bucket is a container of the default
	// account or a storage account. A bucket that does not exist is a NotFound
	// error.
	StoredBytes(ctx context.Context, bucket string) (map[string]int64, error)
}
