package s3

import (
	"net/http"
	"strings"
)

// dataEventOps are the object-level operations. CloudTrail records them only
// as data events, which management event history (LookupEvents) excludes.
//
//nolint:gochecknoglobals // static lookup table
var dataEventOps = map[opID]bool{
	opDeleteObjects: true, opPutObject: true, opCopyObject: true, opGetObject: true,
	opHeadObject: true, opDeleteObject: true, opGetObjectAttributes: true, opRestoreObject: true,
	opGetObjectTagging: true, opPutObjectTagging: true, opDeleteObjectTagging: true,
	opGetObjectRetention: true, opPutObjectRetention: true, opGetObjectLegalHold: true,
	opPutObjectLegalHold: true, opGetObjectACL: true, opPutObjectACL: true,
	opCreateMultipartUpload: true, opUploadPart: true, opUploadPartCopy: true,
	opCompleteMultipart: true, opAbortMultipartUpload: true, opListParts: true,
}

// eventNames maps the operations whose handler name differs from the API name.
//
//nolint:gochecknoglobals // static lookup table
var eventNames = map[opID]string{
	opGetBucketNotification: "GetBucketNotification",
	opPutBucketNotification: "PutBucketNotification",
}

// OperationName returns the S3 API operation of a request for CloudTrail.
// Object-level operations are data events and bucket-level operations are
// management events, so only the latter are named.
func (*Handler) OperationName(r *http.Request) string {
	op, a := classify(r)

	if dataEventOps[op] || op == opNotAllowed || op == opNotificationNotAllowed {
		return ""
	}

	if op == opGetBucketConfig || op == opPutBucketConfig || op == opDeleteBucketConfig {
		return configEventName(op, a.sub)
	}

	if n, ok := eventNames[op]; ok {
		return n
	}

	return string(op)
}

// configEventName names a bucket configuration sub-resource operation, such as
// PutBucketPolicy.
func configEventName(op opID, sub string) string {
	s, ok := findConfigSubresource(func(c *configSubresource) bool { return c.key == sub })
	if !ok {
		return ""
	}

	if op == opGetBucketConfig {
		return s.get
	}

	if op == opPutBucketConfig {
		return s.put
	}

	if s.del != "" {
		return s.del
	}

	return "Delete" + strings.TrimPrefix(s.put, "Put")
}
