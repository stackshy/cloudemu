package driver

import "context"

// ResumableUpload is the object a resumable upload writes, as described when
// the upload started.
type ResumableUpload struct {
	Bucket       string
	Key          string
	ContentType  string
	Metadata     map[string]string
	Attrs        GCSObjectAttrs
	Precondition GCSPrecondition
}

// GCSUploadChunk describes a byte range. End is inclusive, -1 for a probe.
// Total is -1 while unknown. A nil chunk means a complete object.
type GCSUploadChunk struct {
	ContentRange      string
	Start, End, Total int64
	OpenEnd           bool
	// DeferTake leaves the completed bytes sealed for TakeResumableUpload.
	DeferTake bool
}

// ResumableProgress reports the accepted length. On completion the session
// closes and returns its target and bytes unless the caller requested DeferTake.
type ResumableProgress struct {
	Stored   int64
	Complete bool
	Target   *ResumableUpload
	Data     []byte
}

// ResumableUploads holds objects sent in several requests over a session.
// It is an optional capability that only Cloud Storage has. An ID that names no
// open session, or one that expired, is a NotFound error.
type ResumableUploads interface {
	// StartResumableUpload opens a session and returns its ID.
	StartResumableUpload(ctx context.Context, up *ResumableUpload) (id string, err error)
	// AppendResumableUpload adds data and returns how many bytes the session holds.
	// Data whose offset is not the end of what it holds is dropped, so the caller
	// compares stored with what it sent.
	AppendResumableUpload(ctx context.Context, id string, offset int64, data []byte) (stored int64, err error)
	// AppendResumableChunk validates the declared range before storing new bytes.
	AppendResumableChunk(ctx context.Context, id string, chunk *GCSUploadChunk, data []byte) (*ResumableProgress, error)
	// TakeResumableUpload closes the session and returns the object and its bytes.
	TakeResumableUpload(ctx context.Context, id string) (*ResumableUpload, []byte, error)
	// CancelResumableUpload closes the session and drops its bytes.
	CancelResumableUpload(ctx context.Context, id string) error
}
