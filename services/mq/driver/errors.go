package driver

// Amazon MQ exception names. These select the precise X-Amzn-Errortype at the
// wire layer.
const (
	ExNotFound   = "NotFoundException"
	ExBadRequest = "BadRequestException"
	ExConflict   = "ConflictException"
	ExInternal   = "InternalServerErrorException"
)
