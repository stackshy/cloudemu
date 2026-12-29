package driver

// ECRReasonManifestBlobUnknown is the reason of the error for a manifest that
// names content its repository doesn't hold. The error carries a MissingReference.
const ECRReasonManifestBlobUnknown = "MANIFEST_BLOB_UNKNOWN"

// MissingReference is the detail of the error for a manifest that names a blob
// or manifest its repository doesn't hold.
type MissingReference struct {
	Digest string
}
