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

// APIError tags a canonical cloudemu error with the Grafana exception name it
// concerns, so the server can emit the right X-Amzn-Errortype while the
// canonical code still resolves the HTTP status through Unwrap. ResourceID and
// ResourceType fill the members of the same name in the not-found, conflict and
// quota exceptions; Field names the invalid parameter of a ValidationException.
type APIError struct {
	Exception    string
	ResourceID   string
	ResourceType string
	Field        string
	Err          error
}

func (e *APIError) Error() string { return e.Err.Error() }
func (e *APIError) Unwrap() error { return e.Err }
