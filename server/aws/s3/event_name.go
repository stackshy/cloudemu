package s3

import "net/http"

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
	// CloudTrail also logs these bucket-addressed reads as AWS::S3::Object data events.
	opHeadBucket: true, opListObjects: true, opListObjectVersions: true,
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

// Bucket configuration sub-resource keys used by the event name table.
const (
	subPolicy            = "policy"
	subPublicAccessBlock = "publicAccessBlock"
	subWebsite           = "website"
	subCORS              = "cors"
	subReplication       = "replication"
	subOwnershipControls = "ownershipControls"
)

// configEventNames maps a bucket configuration sub-resource to the noun in its
// CloudTrail event names (Get/Put/Delete + noun), where it differs from the
// IAM action: PutBucketCors, PutBucketLifecycle, PutBucketEncryption,
// PutBucketReplication, PutBucketObjectLockConfiguration.
//
//nolint:gochecknoglobals // static lookup table
var configEventNames = map[string]string{
	subPolicy: "BucketPolicy", subCORS: "BucketCors", subWebsite: "BucketWebsite",
	subLifecycle: "BucketLifecycle", subReplication: "BucketReplication",
	subEncryption: "BucketEncryption", subObjectLock: "BucketObjectLockConfiguration",
	subPublicAccessBlock: "BucketPublicAccessBlock", subOwnershipControls: "BucketOwnershipControls",
	subRequestPayment: "BucketRequestPayment", subAccelerate: "AccelerateConfiguration",
	subLogging: "BucketLogging", subLocation: "BucketLocation", subPolicyStatus: "BucketPolicyStatus",
}

// configEventName names a bucket configuration sub-resource operation, such as
// PutBucketPolicy or DeleteBucketCors.
func configEventName(op opID, sub string) string {
	noun, ok := configEventNames[sub]
	if !ok {
		return ""
	}

	if op == opGetBucketConfig {
		return "Get" + noun
	}

	if op == opPutBucketConfig {
		return "Put" + noun
	}

	return "Delete" + noun
}
