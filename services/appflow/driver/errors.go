package driver

// AppFlow exception names. These select the precise X-Amzn-Errortype at the
// wire layer for exceptions that don't map one-to-one to canonical cloudemu
// codes.
const (
	ExResourceNotFound = "ResourceNotFoundException"
	ExConflict         = "ConflictException"
	ExValidation       = "ValidationException"
	ExInternalServer   = "InternalServerException"
	ExUnsupportedOp    = "UnsupportedOperationException"
	ExConnectorServer  = "ConnectorServerException"
)
