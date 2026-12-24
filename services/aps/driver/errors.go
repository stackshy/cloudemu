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

// APIError tags a canonical cloudemu error with the APS exception name it
// concerns, so the server can emit the right X-Amzn-Errortype while the
// canonical code still resolves the HTTP status through Unwrap.
type APIError struct {
	Exception string
	Err       error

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

func (e *APIError) Error() string { return e.Err.Error() }
func (e *APIError) Unwrap() error { return e.Err }
