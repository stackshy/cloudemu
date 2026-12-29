package driver

// Kinesis exception names, used to select the precise X-Amzn-Errortype at the
// wire layer for exceptions that don't map one-to-one to canonical codes.
const (
	ExExpiredIterator = "ExpiredIteratorException"
	ExInvalidArgument = "InvalidArgumentException"
	// ExValidation is the request-shape (model constraint) failure real Kinesis
	// returns as "1 validation error detected: Value ... failed to satisfy
	// constraint ...", e.g. a PartitionKey longer than 256 characters.
	ExValidation = "ValidationException"
	// ExLimitExceeded is returned when a request would exceed a per-resource
	// quota, such as more than 50 tags on a stream or consumer.
	ExLimitExceeded = "LimitExceededException"
)
