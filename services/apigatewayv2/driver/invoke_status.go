package driver

// Statuses of the responses an HTTP API answers itself, without its integration.
const (
	StatusOK              = 200
	StatusPreflight       = 204
	StatusUnauthorized    = 401
	StatusForbidden       = 403
	StatusNotFound        = 404
	StatusPayloadTooLarge = 413
	StatusInternalError   = 500
	StatusGatewayTimeout  = 504
)
