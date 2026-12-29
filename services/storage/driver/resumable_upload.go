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
	// TakeResumableUpload closes the session and returns the object and its bytes.
	TakeResumableUpload(ctx context.Context, id string) (*ResumableUpload, []byte, error)
	// CancelResumableUpload closes the session and drops its bytes.
	CancelResumableUpload(ctx context.Context, id string) error
}
