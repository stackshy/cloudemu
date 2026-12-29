package driver

import "context"

// OCIObjects are objects with the headers, tiers and preconditions of OCI.
type OCIObjects interface {
	PutObjectWith(ctx context.Context, bucket, key string, data []byte, opts OCIPutOptions) (*OCIObjectDetails, error)
	// GetObjectIf and HeadObjectIf read the version versionID, or the current one
	// when it is empty.
	GetObjectIf(ctx context.Context, bucket, key, versionID string, cond OCIReadConditions) (*OCIObjectRead, error)
	HeadObjectIf(ctx context.Context, bucket, key, versionID string, cond OCIReadConditions) (*OCIObjectRead, error)
	ObjectDetailsOf(ctx context.Context, bucket, key string) (*OCIObjectDetails, error)
	ListObjectDetails(
		ctx context.Context, bucket string, opts ListOptions,
	) ([]OCIObjectDetails, []string, string, error)
	RenameObject(ctx context.Context, bucket, sourceName, newName string) (*OCIObjectDetails, error)
	UpdateObjectStorageTier(ctx context.Context, bucket, key, tier string) error
	CreateMultipartUploadWith(ctx context.Context, bucket string, spec OCIMultipartUploadSpec) (*MultipartUpload, error)
	CopyObjectWith(ctx context.Context, spec OCICopySpec) error
	DeleteObjectIf(ctx context.Context, bucket, key, versionID, ifMatch string) (string, bool, error)
}
