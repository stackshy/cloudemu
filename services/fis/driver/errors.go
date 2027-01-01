package driver

// FIS exception names. These select the precise X-Amzn-Errortype at the wire
// layer.
const (
	ExNotFound   = "ResourceNotFoundException"
	ExValidation = "ValidationException"
	ExConflict   = "ConflictException"
	ExQuota      = "ServiceQuotaExceededException"
)
