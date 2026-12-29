package driver

import (
	"context"
	"time"
)

// S3Requests is an OPTIONAL capability, discovered by type assertion: AWS S3
// checks parts of a request before it reads the rest. The checks are no
// operations of their own.
type S3Requests interface {
	CheckPartNumber(partNumber int) error
	// CheckParts refuses to complete a multipart upload without parts. S3 says so
	// even when the upload doesn't exist.
	CheckParts(parts []UploadPart) error
	// CheckCopy refuses a copy of an object onto itself that changes nothing.
	CheckCopy(req *CopyObjectRequest) error
}

// BucketHeader is an OPTIONAL capability, discovered by type assertion: AWS S3
// looks up one bucket.
type BucketHeader interface {
	// HeadBucket returns the bucket; its Region is always set.
	HeadBucket(ctx context.Context, bucket string) (*BucketInfo, error)
}

// UploadPartCopyRequest copies an object, or a byte range of it, into a part of
// a multipart upload.
type UploadPartCopyRequest struct {
	Bucket     string
	Key        string
	UploadID   string
	PartNumber int
	Src        CopySource
	// SrcVersionID selects a specific source version ("" = current version).
	SrcVersionID string
	// SrcRange is the range as the client wrote it, bytes=first-last ("" = all).
	SrcRange string
	// Copy-source preconditions; a zero value means the header was absent.
	IfMatch           string
	IfNoneMatch       string
	IfModifiedSince   time.Time
	IfUnmodifiedSince time.Time
}

// UploadPartCopyResult is the part and the source object it came from.
type UploadPartCopyResult struct {
	ETag               string
	SourceLastModified string
	SourceVersionID    string
}

// S3ReasonNoSuchUpload is the reason of the error for a part copied into an
// upload that doesn't exist, which a missing source must not be mixed up with.
const S3ReasonNoSuchUpload = "NoSuchUpload"

// PartCopier is an OPTIONAL capability, discovered by type assertion: AWS S3
// fills a part of a multipart upload from an existing object.
type PartCopier interface {
	UploadPartCopy(ctx context.Context, req *UploadPartCopyRequest) (*UploadPartCopyResult, error)
}
