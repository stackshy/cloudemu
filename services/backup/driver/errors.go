package driver

// AWS Backup exception names. These select the precise X-Amzn-Errortype header
// at the wire layer so the real SDK decodes the matching typed exception.
const (
	ExResourceNotFound = "ResourceNotFoundException"
	ExAlreadyExists    = "AlreadyExistsException"
	ExInvalidParameter = "InvalidParameterValueException"
	ExInvalidRequest   = "InvalidRequestException"
	ExMissingParameter = "MissingParameterValueException"
	ExLimitExceeded    = "LimitExceededException"
	ExInvalidState     = "InvalidResourceStateException"
	ExServiceUnavail   = "ServiceUnavailableException"
)
