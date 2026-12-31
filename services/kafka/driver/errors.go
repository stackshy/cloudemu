package driver

// Amazon MSK (Kafka) modeled exception names. These select the precise
// X-Amzn-Errortype at the wire layer so the SDK deserializes the exact typed
// error the caller expects. See the kafka SDK's types/errors.go.
const (
	ExBadRequest         = "BadRequestException"
	ExNotFound           = "NotFoundException"
	ExConflict           = "ConflictException"
	ExUnauthorized       = "UnauthorizedException"
	ExForbidden          = "ForbiddenException"
	ExInternalServer     = "InternalServerErrorException"
	ExServiceUnavailable = "ServiceUnavailableException"
	ExTooManyRequests    = "TooManyRequestsException"
)
