package driver

// SES v2 exception names that don't map one-to-one to canonical codes, carried
// explicitly so the wire layer can emit the precise X-Amzn-Errortype.
const (
	ExMessageRejected = "MessageRejected"
)
