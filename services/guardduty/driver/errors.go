package driver

// GuardDuty modeled exception names. GuardDuty's REST-JSON API returns a small
// set of exceptions; these select the precise X-Amzn-Errortype at the wire
// layer for exceptions that don't map one-to-one to canonical cloudemu codes.
const (
	ExBadRequest       = "BadRequestException"
	ExConflict         = "ConflictException"
	ExResourceNotFound = "ResourceNotFoundException"
	ExAccessDenied     = "AccessDeniedException"
	ExInternal         = "InternalServerErrorException"
)
