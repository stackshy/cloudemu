package driver

// Resource Explorer exception names, as the API model spells them.
const (
	ExAccessDenied = "AccessDeniedException"
	ExConflict     = "ConflictException"
	ExNotFound     = "ResourceNotFoundException"
	ExUnauthorized = "UnauthorizedException"
	ExValidation   = "ValidationException"
)

// APIError tags a canonical cloudemu error with the Resource Explorer exception
// it maps to, so the wire layer can name it exactly.
type APIError struct {
	Exception string
	Err       error
}

func (e *APIError) Error() string { return e.Err.Error() }
func (e *APIError) Unwrap() error { return e.Err }
