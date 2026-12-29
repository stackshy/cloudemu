package driver

import (
	"context"
	"net/url"
)

// LayerAvailability is what ECR knows about a layer digest. FailureCode is set
// for a digest that is not one.
type LayerAvailability struct {
	Digest        string
	Available     bool
	Size          int64
	FailureCode   string
	FailureReason string
}

// LayerPusher is an OPTIONAL capability, discovered by type assertion: AWS ECR
// takes layers through its own API, next to the registry v2 protocol.
type LayerPusher interface {
	// FinishLayerUpload stores the upload as a layer and returns its digest.
	FinishLayerUpload(ctx context.Context, repository, uploadID string, digests []string) (string, error)
	// CheckLayers reports each digest in the order asked for.
	CheckLayers(ctx context.Context, repository string, digests []string) ([]LayerAvailability, error)
}

// ImageID names an image by digest, by tag, or by both.
type ImageID struct {
	Digest string
	Tag    string
}

// ImageSelector is an OPTIONAL capability, discovered by type assertion: AWS
// ECR describes chosen images and refuses an id that matches none.
type ImageSelector interface {
	// SelectImages returns the images ids name, or every image with the tag
	// status (TAGGED, UNTAGGED or any) when ids is empty.
	SelectImages(ctx context.Context, repository string, ids []ImageID, tagStatus string) ([]ImageDetail, error)
}

// LayerDownloadPresigner is an OPTIONAL capability, discovered by type
// assertion: it signs the link AWS ECR hands out for a layer.
type LayerDownloadPresigner interface {
	PresignLayerDownload(ctx context.Context, registryID, repository, digest string) (path string, query url.Values, err error)
}

// LayerUploads is an OPTIONAL capability, discovered by type assertion: AWS ECR
// takes a layer in parts, over its own API or the registry v2 protocol.
type LayerUploads interface {
	StartLayerUpload(ctx context.Context, repository string) (string, error)
	// UploadLayerPart appends data at start and returns the size so far.
	UploadLayerPart(ctx context.Context, repository, uploadID string, start int64, data []byte) (int64, error)
	LayerUploadStatus(ctx context.Context, repository, uploadID string) (int64, error)
	CancelLayerUpload(ctx context.Context, repository, uploadID string) error
	CompleteLayerUpload(ctx context.Context, repository, uploadID, digest string, data []byte) (int64, error)
}

// LayerAPI is an OPTIONAL capability, discovered by type assertion: what the
// layer calls of the AWS ECR API need.
type LayerAPI interface {
	LayerUploads
	LayerPusher
}

// LayerBlobs is an OPTIONAL capability, discovered by type assertion: the blobs
// AWS ECR stores for the layers and configs of images.
type LayerBlobs interface {
	StatBlob(ctx context.Context, repository, digest string) (int64, error)
	GetBlob(ctx context.Context, repository, digest string) ([]byte, error)
	PutBlob(ctx context.Context, repository, digest string, data []byte) (int64, error)
	MountBlob(ctx context.Context, repository, from, digest string) (int64, error)
	MissingBlobs(ctx context.Context, repository string, digests []string) ([]string, error)
	PresignBlobDownload(ctx context.Context, registryID, repository, digest string) (path string, query url.Values, err error)
	// GetSignedBlob returns the blob a signed link names, if its signature holds.
	GetSignedBlob(ctx context.Context, region, accountID, repository, digest string, query url.Values) ([]byte, error)
}

// RegistryDataPlane is an OPTIONAL capability, discovered by type assertion: what
// the registry v2 protocol of AWS ECR needs.
type RegistryDataPlane interface {
	ContainerRegistry
	RegistryAccountSettings
	LayerUploads
	LayerBlobs
	ManifestChecker
	// LookupImage returns an image without counting a pull.
	LookupImage(ctx context.Context, repository, reference string) (*ImageDetail, error)
}
