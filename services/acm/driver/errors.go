package driver

// ACM exception names, used to select the precise X-Amzn-Errortype at the wire
// layer. ACM models several distinct exceptions (InvalidArnException,
// InvalidParameterException, …) that don't map one-to-one to canonical codes, so
// errors carry the exception they concern.
const (
	ExInvalidArn                     = "InvalidArnException"
	ExInvalidDomainValidationOptions = "InvalidDomainValidationOptionsException"
	ExInvalidParameter               = "InvalidParameterException"
	ExInvalidState                   = "InvalidStateException"
	ExRequestInProgress              = "RequestInProgressException"
	ExTooManyTags                    = "TooManyTagsException"
)
