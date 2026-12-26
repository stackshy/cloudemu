package s3

import (
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsrestxml"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	codeInvalidObjectState        = "InvalidObjectState"
	codeInvalidRequest            = "InvalidRequest"
	codeNoSuchBucket              = "NoSuchBucket"
	codeNoSuchBucketPolicy        = "NoSuchBucketPolicy"
	codeNoSuchPublicAccessBlock   = "NoSuchPublicAccessBlockConfiguration"
	codeOwnershipControlsNotFound = "OwnershipControlsNotFoundError"
)

// errorTable holds the S3 answers and the codes of the errors a handler finds
// before or after the driver call.
func errorTable() wire.Table[awsrestxml.Entry] {
	base := awsrestxml.S3Errors()
	denied := base.Codes[cerrors.PermissionDenied].Status

	return base.With(wire.Table[awsrestxml.Entry]{Reasons: awsrestxml.Reasons(map[int][]string{
		http.StatusBadRequest: {
			"BadDigest", "BadRequest", "IllegalVersioningConfigurationException", "IncompleteBody", "InvalidBucketName", "InvalidDigest",
			codeInvalidRequest, "InvalidTag", "MalformedXML",
		},
		denied: {codeInvalidObjectState, "ObjectAlreadyInActiveTierError"},
		http.StatusNotFound: {
			codeNoSuchBucket, codeNoSuchBucketPolicy, "NoSuchCORSConfiguration", "NoSuchLifecycleConfiguration", "NoSuchObjectLockConfiguration",
			codeNoSuchPublicAccessBlock, "NoSuchTagSet", "NoSuchWebsiteConfiguration", "ObjectLockConfigurationNotFoundError",
			codeOwnershipControlsNotFound, "ReplicationConfigurationNotFoundError",
		},
		http.StatusMethodNotAllowed:             {"MethodNotAllowed"},
		http.StatusConflict:                     {"InvalidBucketState", "RestoreAlreadyInProgress"},
		http.StatusPreconditionFailed:           {"PreconditionFailed"},
		http.StatusRequestedRangeNotSatisfiable: {"InvalidRange"},
	})})
}

// bucketErrorTable holds the answers when the missing resource is the bucket.
func bucketErrorTable() wire.Table[awsrestxml.Entry] {
	return errorTable().With(wire.Table[awsrestxml.Entry]{Codes: map[cerrors.Code]awsrestxml.Entry{
		cerrors.NotFound: {Status: http.StatusNotFound, Code: codeNoSuchBucket},
	}})
}

// multipartErrorTable holds the answers of the multipart operations, where a
// missing resource is the upload, not the object key.
func multipartErrorTable() wire.Table[awsrestxml.Entry] {
	return errorTable().With(wire.Table[awsrestxml.Entry]{Codes: map[cerrors.Code]awsrestxml.Entry{
		cerrors.NotFound: {Status: http.StatusNotFound, Code: "NoSuchUpload"},
	}})
}

// completeMultipartErrorTable adds the bad part reference (an unknown part
// number or an ETag that does not match the stored part) of
// CompleteMultipartUpload.
func completeMultipartErrorTable() wire.Table[awsrestxml.Entry] {
	return multipartErrorTable().With(wire.Table[awsrestxml.Entry]{Codes: map[cerrors.Code]awsrestxml.Entry{
		cerrors.InvalidArgument: {Status: http.StatusBadRequest, Code: "InvalidPart"},
	}})
}

// objectLockErrorTable holds the answers of the retention and legal hold
// operations: a bucket created without Object Lock is an InvalidRequest.
func objectLockErrorTable() wire.Table[awsrestxml.Entry] {
	return errorTable().With(wire.Table[awsrestxml.Entry]{Codes: map[cerrors.Code]awsrestxml.Entry{
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: codeInvalidRequest},
	}})
}

// writeErr writes a driver error. S3 tells a missing bucket (NoSuchBucket) from
// a missing object (NoSuchKey).
func writeErr(w http.ResponseWriter, err error) {
	if bucketMissing(err) {
		writeTableErr(w, bucketErrorTable(), err)
		return
	}

	writeTableErr(w, errorTable(), err)
}

func writeMultipartErr(w http.ResponseWriter, err error) {
	writeTableErr(w, multipartErrorTable(), err)
}

func writeCompleteMultipartErr(w http.ResponseWriter, err error) {
	writeTableErr(w, completeMultipartErrorTable(), err)
}

func writeObjectLockErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		writeTableErr(w, objectLockErrorTable(), err)
		return
	}

	writeErr(w, err)
}

// writeCopyErr maps a copy driver error: a failed copy-source precondition is
// 412 PreconditionFailed; everything else follows the standard mapping.
func writeCopyErr(w http.ResponseWriter, err error) {
	// An archived source that is not restored is InvalidObjectState, not a
	// failed copy-source precondition.
	if writeInvalidObjectState(w, err) {
		return
	}

	if cerrors.IsFailedPrecondition(err) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "PreconditionFailed",
			"At least one of the preconditions you specified did not hold."))
		return
	}

	writeErr(w, err)
}

// writeTableErr writes a rejected tag set with its own S3 code, an archived
// object as InvalidObjectState and any other error as errs answers it.
func writeTableErr(w http.ResponseWriter, errs wire.Table[awsrestxml.Entry], err error) {
	var tagErr *driver.TagError
	if errors.As(err, &tagErr) {
		err = cerrors.NewReason(cerrors.InvalidArgument, tagErr.Code, tagErr.Message)
	}

	if writeInvalidObjectState(w, err) {
		return
	}

	awsrestxml.WriteS3CErr(w, errs, err)
}

// bucketMissing reports whether a NotFound error names a bucket rather
// than an object. The driver formats object misses as `object ... not
// found in bucket ...` and bucket misses as `[source |destination ]bucket
// ... not found`, so exclude the object form first, then require the word
// bucket. That is robust to the source/destination copy variants.
func bucketMissing(err error) bool {
	msg := cerrors.Message(err)

	return cerrors.IsNotFound(err) && !strings.HasPrefix(msg, "object ") && strings.Contains(msg, "bucket ")
}
