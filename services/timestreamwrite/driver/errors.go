package driver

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

// APIError tags a canonical cloudemu error with the Timestream exception name it
// should surface as on the wire, so the server renders the exact __type the SDK
// expects rather than a generic code map.
type APIError struct {
	Exception string
	Err       error
}

func (e *APIError) Error() string { return e.Err.Error() }
func (e *APIError) Unwrap() error { return e.Err }

// RejectedRecord is one record WriteRecords refused. ExistingVersion is set
// when the rejection is a version conflict.
type RejectedRecord struct {
	RecordIndex     int32
	Reason          string
	ExistingVersion *int64
}

// RejectedRecordsError is returned by WriteRecords when one or more records
// were refused. The remaining records of the request were still ingested.
type RejectedRecordsError struct {
	Records []RejectedRecord
}

func (*RejectedRecordsError) Error() string {
	return "RejectedRecordsException: one or more records were rejected"
}
