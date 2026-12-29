package driver

// OpenSearch Service exception names. These select the precise
// X-Amzn-Errortype at the wire layer for exceptions that don't map one-to-one
// to canonical cloudemu codes.
const (
	ExResourceNotFound       = "ResourceNotFoundException"
	ExResourceAlreadyExists  = "ResourceAlreadyExistsException"
	ExValidation             = "ValidationException"
	ExLimitExceeded          = "LimitExceededException"
	ExInternal               = "InternalException"
	ExInvalidPaginationToken = "InvalidPaginationTokenException"
	// ExDependencyFailure is what the index operations return when the domain's
	// cluster cannot serve them.
	ExDependencyFailure = "DependencyFailureException"
)
