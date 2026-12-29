package driver

// EventBridge Scheduler exception names. These select the precise
// X-Amzn-Errortype at the wire layer for exceptions that do not map one-to-one
// to canonical cloudemu codes.
const (
	ExResourceNotFound     = "ResourceNotFoundException"
	ExValidation           = "ValidationException"
	ExConflict             = "ConflictException"
	ExServiceQuotaExceeded = "ServiceQuotaExceededException"
	ExThrottling           = "ThrottlingException"
	ExInternalServer       = "InternalServerException"
)
