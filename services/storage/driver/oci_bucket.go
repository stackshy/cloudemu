package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// OCIBuckets are buckets with a compartment and the settings of OCI.
type OCIBuckets interface {
	// Namespace returns the Object Storage namespace of the tenancy.
	Namespace() string
	Metadata(ctx context.Context) OCINamespaceMetadata
	Scope(bucket string) scope.Scope
	CreateBucketWith(ctx context.Context, spec OCIBucketSpec) (*OCIBucket, error)
	BucketDetails(ctx context.Context, name string) (*OCIBucket, error)
	UpdateBucket(ctx context.Context, name string, upd OCIBucketUpdate) (*OCIBucket, error)
	ListBucketsIn(ctx context.Context, compartmentID string) ([]OCIBucket, error)
	DeleteBucketIf(ctx context.Context, name, ifMatch string) error
	AllowAnonymousRead(ctx context.Context, bucket string, list bool) error
}

// OCIBucketLifecycle is the lifecycle policy of a bucket.
type OCIBucketLifecycle interface {
	PutLifecyclePolicy(ctx context.Context, bucket string, rules []OCILifecycleRule) (*OCILifecyclePolicy, error)
	GetLifecyclePolicy(ctx context.Context, bucket string) (*OCILifecyclePolicy, error)
	DeleteLifecyclePolicy(ctx context.Context, bucket string) error
}
