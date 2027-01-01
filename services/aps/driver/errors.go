package driver

// APS exception names. These select the precise X-Amzn-Errortype at the wire
// layer for exceptions that don't map one-to-one to canonical cloudemu codes.
const (
	ExResourceNotFound     = "ResourceNotFoundException"
	ExValidation           = "ValidationException"
	ExConflict             = "ConflictException"
	ExServiceQuotaExceeded = "ServiceQuotaExceededException"
	ExAccessDenied         = "AccessDeniedException"
	ExThrottling           = "ThrottlingException"
	ExInternalServer       = "InternalServerException"
)
