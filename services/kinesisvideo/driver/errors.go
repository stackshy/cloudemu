package driver

// Kinesis Video Streams exception names. These select the precise
// X-Amzn-Errortype at the wire layer for exceptions that do not map one-to-one
// to canonical cloudemu codes.
const (
	ExResourceNotFound        = "ResourceNotFoundException"
	ExResourceInUse           = "ResourceInUseException"
	ExInvalidArgument         = "InvalidArgumentException"
	ExInvalidResourceFormat   = "InvalidResourceFormatException"
	ExVersionMismatch         = "VersionMismatchException"
	ExTagsPerResourceExceeded = "TagsPerResourceExceededLimitException"
)
