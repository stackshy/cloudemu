package driver

// Grafana exception names. These select the precise X-Amzn-Errortype at the
// wire layer for exceptions that do not map one-to-one to canonical cloudemu
// codes.
const (
	ExResourceNotFound = "ResourceNotFoundException"
	ExValidation       = "ValidationException"
	ExConflict         = "ConflictException"
	ExAccessDenied     = "AccessDeniedException"
	ExInternalServer   = "InternalServerException"
	ExQuotaExceeded    = "ServiceQuotaExceededException"
)

// ErrorDetail holds the members a Grafana exception has besides its message.
// ResourceID and ResourceType are those of the not-found, conflict and quota
// exceptions; Field names the invalid parameter of a ValidationException.
type ErrorDetail struct {
	ResourceID   string
	ResourceType string
	Field        string
}
