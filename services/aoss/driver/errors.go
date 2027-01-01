package driver

// OpenSearch Serverless exception names, as they appear in the __type member of
// a JSON 1.0 error body and the X-Amzn-Errortype header. These are the exact
// names the aws-sdk-go-v2/service/opensearchserverless client matches on.
const (
	ExValidation           = "ValidationException"
	ExResourceNotFound     = "ResourceNotFoundException"
	ExConflict             = "ConflictException"
	ExServiceQuotaExceeded = "ServiceQuotaExceededException"
	ExInternalServer       = "InternalServerException"
)
