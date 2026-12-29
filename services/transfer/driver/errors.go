package driver

// Transfer Family exception names, used to select the precise __type at the
// wire layer. These mirror the typed exceptions the
// aws-sdk-go-v2/service/transfer client models so callers can errors.As them.
const (
	ExResourceNotFound = "ResourceNotFoundException"
	ExResourceExists   = "ResourceExistsException"
	ExInvalidRequest   = "InvalidRequestException"
	ExThrottling       = "ThrottlingException"
	ExInternalService  = "InternalServiceError"
)
