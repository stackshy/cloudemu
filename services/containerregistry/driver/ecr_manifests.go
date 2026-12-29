package driver

import "context"

// ECRReasonManifestBlobUnknown is the reason of the error for a manifest that
// names content its repository doesn't hold. The error carries a MissingReference.
const ECRReasonManifestBlobUnknown = "MANIFEST_BLOB_UNKNOWN"

// MissingReference is the detail of the error for a manifest that names a blob
// or manifest its repository doesn't hold.
type MissingReference struct {
	Digest string
}

// ManifestPush is a manifest a registry client pushes. ContentType is the header
// the client sent.
type ManifestPush struct {
	Repository  string
	Tag         string
	Digest      string
	ContentType string
	Body        []byte
}

// ManifestChecker is an OPTIONAL capability, discovered by type assertion: AWS
// ECR checks a pushed manifest before it stores the image.
type ManifestChecker interface {
	// CheckManifest returns the image PutImage takes. It is no operation of its own.
	CheckManifest(ctx context.Context, push *ManifestPush) (*ImageManifest, error)
}
