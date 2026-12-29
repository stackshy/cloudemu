package driver

import "context"

// MultipartTagger is an OPTIONAL capability, discovered by type assertion: AWS
// S3 takes the tags of an object when its multipart upload starts.
type MultipartTagger interface {
	CreateMultipartUploadWithTagging(
		ctx context.Context, bucket, key, contentType string, tags map[string]string,
	) (*MultipartUpload, error)
}
