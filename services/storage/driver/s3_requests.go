package driver

import (
	"context"
	"net"
	"time"
)

const (
	minBucketNameLen = 3
	maxBucketNameLen = 63
)

// ValidBucketName reports whether name satisfies S3's general-purpose bucket
// naming rules: 3-63 chars; lowercase letters, digits, hyphens and dots only;
// begins and ends with a letter or digit; no adjacent periods; not formatted as
// an IP address. See
// https://docs.aws.amazon.com/AmazonS3/latest/userguide/bucketnamingrules.html
func ValidBucketName(name string) bool {
	if len(name) < minBucketNameLen || len(name) > maxBucketNameLen {
		return false
	}

	if net.ParseIP(name) != nil {
		return false
	}

	for i := 0; i < len(name); i++ {
		if !validBucketNameChar(name, i) {
			return false
		}
	}

	return true
}

// validBucketNameChar reports whether name[i] is legal at its position: an
// interior-only hyphen/dot (no leading/trailing, no adjacent periods) or a
// lowercase alphanumeric.
func validBucketNameChar(name string, i int) bool {
	c := name[i]

	if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
		return true
	}

	if c != '-' && c != '.' {
		return false
	}

	if i == 0 || i == len(name)-1 {
		return false
	}

	return c != '.' || name[i-1] != '.'
}

// S3Requests is an OPTIONAL capability, discovered by type assertion: AWS S3
// checks parts of a request before it reads the rest. The checks are no
// operations of their own.
type S3Requests interface {
	CheckBucketName(name string) error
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
