package driver

// Exceptions the operations name as the reason of an error. CreateStack and UpdateStack return
// ExceptionInsufficientCapabilities when the caller did not acknowledge a
// required capability.
const (
	ExceptionAlreadyExists            = "AlreadyExistsException"
	ExceptionChangeSetNotFound        = "ChangeSetNotFound"
	ExceptionInsufficientCapabilities = "InsufficientCapabilitiesException"
	ExceptionInvalidChangeSetStatus   = "InvalidChangeSetStatus"
	ExceptionLimitExceeded            = "LimitExceededException"
	ExceptionTokenAlreadyExists       = "TokenAlreadyExistsException"
)
