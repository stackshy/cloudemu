package driver

import "context"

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
