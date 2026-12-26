package s3

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsrestxml"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// errorTable holds the S3 answers with those of a rejected tag set.
func errorTable() wire.Table[awsrestxml.Entry] {
	return awsrestxml.S3Errors().With(wire.Table[awsrestxml.Entry]{Reasons: map[string]awsrestxml.Entry{
		driver.S3ReasonInvalidTag:  {Status: http.StatusBadRequest, Code: "InvalidTag"},
		driver.S3ReasonTooManyTags: {Status: http.StatusBadRequest, Code: "BadRequest"},
	}})
}

// bucketErrorTable holds the answers when the missing resource is the bucket.
func bucketErrorTable() wire.Table[awsrestxml.Entry] {
	return errorTable().With(wire.Table[awsrestxml.Entry]{Codes: map[cerrors.Code]awsrestxml.Entry{
		cerrors.NotFound: {Status: http.StatusNotFound, Code: "NoSuchBucket"},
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
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: "InvalidRequest"},
	}})
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	awsrestxml.WriteS3Error(w, status, code, msg)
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
		writeError(w, http.StatusPreconditionFailed, "PreconditionFailed",
			"At least one of the preconditions you specified did not hold.")
		return
	}

	writeErr(w, err)
}

// writeTableErr writes an archived object as InvalidObjectState and any other
// error as errs answers it.
func writeTableErr(w http.ResponseWriter, errs wire.Table[awsrestxml.Entry], err error) {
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
