package driver

// Amazon Location Service exception names. These select the precise
// X-Amzn-Errortype at the wire layer for exceptions that do not map one-to-one
// to canonical cloudemu codes.
const (
	ExResourceNotFound = "ResourceNotFoundException"
	ExConflict         = "ConflictException"
	ExValidation       = "ValidationException"
	ExAccessDenied     = "AccessDeniedException"
	ExThrottling       = "ThrottlingException"
	ExInternalServer   = "InternalServerException"
)
