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

// ErrorDetail holds the members an APS exception has besides its message.
type ErrorDetail struct {
	// ResourceID and ResourceType identify the affected resource on
	// ResourceNotFound, Conflict and ServiceQuotaExceeded exceptions.
	ResourceID   string
	ResourceType string

	// Field names the offending input member of a ValidationException, if one
	// is to blame.
	Field string

	// QuotaCode is the Service Quotas code (L-...) of the exceeded quota. It is
	// empty for a quota AWS publishes no code for.
	QuotaCode string
}
