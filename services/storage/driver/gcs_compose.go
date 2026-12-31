package driver

import "context"

// GCSComposer composes objects and sets the properties of the result.
type GCSComposer interface {
	ComposeWithAttrsGCS(
		ctx context.Context, bucket, dstKey string, srcs []GCSComposeSource, contentType string,
		metadata map[string]string, attrs *GCSObjectAttrs, pre GCSPrecondition,
	) (*ObjectInfo, error)
}
