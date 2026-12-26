package gcs

import (
	"context"
	"encoding/json"

	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// softDeleteStore is the optional capability backing soft delete policies,
// soft-deleted reads and objects.restore.
type softDeleteStore interface {
	SetBucketSoftDeletePolicyGCS(ctx context.Context, bucket string, seconds int64) error
	BucketSoftDeletePolicyGCS(ctx context.Context, bucket string) (seconds int64, effective string, err error)
	ListSoftDeletedGCS(ctx context.Context, bucket string, opts *storagedriver.ListOptions) (*storagedriver.ListResult, error)
	HeadSoftDeletedGCS(ctx context.Context, bucket, key string, generation int64) (*storagedriver.ObjectInfo, error)
	RestoreObjectGCS(
		ctx context.Context, bucket, key string, generation int64, pre storagedriver.GCSPrecondition,
	) (*storagedriver.ObjectInfo, error)
}

// objectRewriter is the optional capability behind rewriteTo and copyTo.
type objectRewriter interface {
	RewriteObjectGCS(ctx context.Context, req *storagedriver.GCSRewriteRequest) (*storagedriver.GCSRewriteResult, error)
}

// attrComposer composes objects and sets the destination's system properties.
type attrComposer interface {
	ComposeWithAttrsGCS(
		ctx context.Context, bucket, dstKey string, srcs []storagedriver.GCSComposeSource, contentType string,
		metadata map[string]string, attrs *storagedriver.GCSObjectAttrs, pre storagedriver.GCSPrecondition,
	) (*storagedriver.ObjectInfo, error)
}

// settingsStore is the optional capability for object retention, the default
// event-based hold and the verbatim bucket settings.
type settingsStore interface {
	EnableObjectRetentionGCS(ctx context.Context, bucket string) error
	ObjectRetentionEnabledGCS(ctx context.Context, bucket string) (bool, error)
	SetBucketDefaultHoldGCS(ctx context.Context, bucket string, on bool) error
	ValidateStorageClassGCS(class string) error
	ValidateEncryptionGCS(encryption json.RawMessage) error
	SetBucketExtrasGCS(ctx context.Context, bucket string, patch map[string]json.RawMessage, replace bool) error
	BucketSettingsGCS(ctx context.Context, bucket string) (bool, map[string]json.RawMessage, error)
}

// keyVerifier checks a customer-supplied key hash against an object's.
type keyVerifier interface {
	VerifyCustomerKeyGCS(objectSHA256, suppliedSHA256 string) error
}
