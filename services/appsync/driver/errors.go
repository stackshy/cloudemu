package driver

// AppSync exception names. These select the precise X-Amzn-Errortype at the
// wire layer for exceptions that don't map one-to-one to canonical cloudemu
// codes.
const (
	ExNotFound        = "NotFoundException"
	ExBadRequest      = "BadRequestException"
	ExConcurrentMod   = "ConcurrentModificationException"
	ExAPIKeyValidity  = "ApiKeyValidityOutOfBoundsException"
	ExInternalFailure = "InternalFailureException"
)
