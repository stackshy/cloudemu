package s3control

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsrestxml"
)

// errorTable holds the S3 Control error codes: the S3 ones, with the bucket as
// the resource.
// https://docs.aws.amazon.com/AmazonS3/latest/API/ErrorResponses.html
func errorTable() wire.Table[awsrestxml.Entry] {
	return awsrestxml.S3Errors().With(wire.Table[awsrestxml.Entry]{Codes: map[cerrors.Code]awsrestxml.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: "NoSuchBucket"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: "InvalidRequest"},
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Code: "InvalidBucketState"},
	}, Reasons: awsrestxml.Reasons(map[int][]string{
		http.StatusBadRequest:       {"MalformedXML"},
		http.StatusMethodNotAllowed: {"MethodNotAllowed"},
	})})
}

// writeErr writes err without an XML namespace, as S3 Control does.
func writeErr(w http.ResponseWriter, err error) {
	awsrestxml.WriteErrorResponseCErr(w, "", errorTable(), err)
}
