package driver

import "context"

// GCSACLs is the access control lists of buckets and objects. Entries are JSON. A
// missing bucket, object or entity is NotFound; a bad entity or role, or uniform
// bucket-level access, is InvalidArgument.
type GCSACLs interface {
	// Object ACL methods target a specific generation.
	GetObjectACLGCS(ctx context.Context, bucket, object, entity string, generation int64) ([]byte, error)
	SetObjectACLGCS(ctx context.Context, bucket, object, mode string, generation int64, entry []byte) ([]byte, error)
	DeleteObjectACLGCS(ctx context.Context, bucket, object, entity string, generation int64) error
	ListObjectACLGCS(ctx context.Context, bucket, object string, generation int64) ([]byte, error)
	ListACLGCS(ctx context.Context, bucket, scope, object string) ([]byte, error)
	GetACLGCS(ctx context.Context, bucket, scope, object, entity string) ([]byte, error)
	SetACLGCS(ctx context.Context, bucket, scope, object, mode string, entry []byte) ([]byte, error)
	ReplaceACLGCS(ctx context.Context, bucket, scope, object string, entries []byte) error
	DeleteACLGCS(ctx context.Context, bucket, scope, object, entity string) error
	ApplyPredefinedACLGCS(ctx context.Context, bucket, scope, object, predefined string) error
	ValidatePredefinedACLGCS(ctx context.Context, bucket, scope, predefined string) error
}
