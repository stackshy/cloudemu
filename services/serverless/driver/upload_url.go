package driver

import "context"

// SourceUploads holds function source between generateUploadUrl and create.
// It is an optional capability that only GCP Cloud Functions has.
type SourceUploads interface {
	// GenerateUploadURL opens an empty upload slot and returns its token.
	GenerateUploadURL(ctx context.Context) (token string, err error)
	// PutUpload stores the uploaded source, replacing an earlier upload.
	// A token that names no open slot is a NotFound error.
	PutUpload(ctx context.Context, token string, code []byte) error
	// TakeUpload returns the uploaded source and closes the slot. A token
	// without an upload is an InvalidArgument error.
	TakeUpload(ctx context.Context, token string) ([]byte, error)
}
