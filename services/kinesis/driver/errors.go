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

// APIError tags a canonical cloudemu error with the Kinesis exception name it
// concerns, so the server can emit the right X-Amzn-Errortype while GetCode
// still resolves the HTTP status through Unwrap.
type APIError struct {
	Exception string
	Err       error
}

func (e *APIError) Error() string { return e.Err.Error() }
func (e *APIError) Unwrap() error { return e.Err }
