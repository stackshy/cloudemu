package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// Amazon Timestream Write exception names, as they appear in the __type member
// of a JSON 1.0 error body. These are the exact names the
// aws-sdk-go-v2/service/timestreamwrite client (and terraform-provider-aws)
// match on.
const (
	ExValidation           = "ValidationException"
	ExResourceNotFound     = "ResourceNotFoundException"
	ExConflict             = "ConflictException"
	ExThrottling           = "ThrottlingException"
	ExServiceQuotaExceeded = "ServiceQuotaExceededException"
	ExInternalServer       = "InternalServerException"
	ExRejectedRecords      = "RejectedRecordsException"
)

// RejectedRecord is one record WriteRecords refused. ExistingVersion is set
// when the rejection is a version conflict.
type RejectedRecord struct {
	RecordIndex     int32
	Reason          string
	ExistingVersion *int64
}

// RejectedRecords is the RejectedRecordsException WriteRecords returns when one or
// more records were refused, with the records as its details. The remaining
// records of the request were still ingested.
func RejectedRecords(records []RejectedRecord) error {
	return cerrors.NewReason(cerrors.InvalidArgument, ExRejectedRecords,
		"One or more records have been rejected. See RejectedRecords for details.").WithDetails(records)
}
