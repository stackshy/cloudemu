package snapshot

import "encoding/json"

// Persister is implemented by a wire handler that owns state worth keeping
// across a restart. ExportState leaves file bytes out when includeAssets is
// false (--persist-metadata-only), as S3 leaves object bodies out. ImportState
// replaces the handler's state with the exported blob.
type Persister interface {
	ExportState(includeAssets bool) (json.RawMessage, error)
	ImportState(json.RawMessage) error
}
