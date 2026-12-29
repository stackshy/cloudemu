package s3

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// maxUploadPartNumber is S3's upper bound on multipart part numbers.
const maxUploadPartNumber = 10000

var _ driver.S3Requests = (*Mock)(nil)

// CheckBucketName implements driver.S3Requests. CreateBucket itself takes any
// name, so programs that use the Go API are free in their names.
//
//cloudemu:nointercept a check that belongs to the intercepted CreateBucket after it; no AWS operation
func (*Mock) CheckBucketName(name string) error {
	if !driver.ValidBucketName(name) {
		return cerrors.NewReason(cerrors.InvalidArgument, "InvalidBucketName", "The specified bucket is not valid.")
	}

	return nil
}

// CheckPartNumber implements driver.S3Requests.
//
//cloudemu:nointercept a check that belongs to the intercepted UploadPart after it; no AWS operation
func (*Mock) CheckPartNumber(partNumber int) error {
	if partNumber < 1 || partNumber > maxUploadPartNumber {
		return cerrors.New(cerrors.InvalidArgument, "Part number must be an integer between 1 and 10000, inclusive")
	}

	return nil
}

// CheckParts implements driver.S3Requests.
//
//cloudemu:nointercept a check that belongs to the intercepted CompleteMultipartUpload after it; no AWS operation
func (*Mock) CheckParts(parts []driver.UploadPart) error {
	return checkPartsListed(parts)
}

func checkPartsListed(parts []driver.UploadPart) error {
	if len(parts) == 0 {
		return cerrors.NewReason(cerrors.InvalidArgument, "MalformedXML",
			"the CompleteMultipartUpload request must contain at least one part")
	}

	return nil
}

// CheckCopy implements driver.S3Requests. S3 allows a copy of the current
// version onto itself that changes the metadata, storage class, website
// redirect location or encryption, and rejects any other.
//
//cloudemu:nointercept a check that belongs to the intercepted CopyObjectV2 after it; no AWS operation
func (*Mock) CheckCopy(req *driver.CopyObjectRequest) error {
	if req.ReplaceMetadata || req.SrcVersionID != "" || req.SystemProps.StorageClass != "" || req.ChangesAttributes ||
		req.Src.Bucket != req.DstBucket || req.Src.Key != req.DstKey {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, "InvalidRequest",
		"This copy request is illegal because it is trying to copy an object to itself without "+
			"changing the object's metadata, storage class, website redirect location or encryption attributes.")
}
