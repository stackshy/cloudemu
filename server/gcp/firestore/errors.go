package firestore

import "net/http"

// google.rpc.Code status names used on the wire.
const (
	statusInvalidArgument    = "INVALID_ARGUMENT"
	statusNotFound           = "NOT_FOUND"
	statusAlreadyExists      = "ALREADY_EXISTS"
	statusFailedPrecondition = "FAILED_PRECONDITION"
	statusAborted            = "ABORTED"
	statusInternal           = "INTERNAL"
	statusUnimplemented      = "UNIMPLEMENTED"
)

//nolint:gochecknoglobals // static lookup table
var rpcCodes = map[string]int{
	statusInvalidArgument:    3,
	statusNotFound:           5,
	statusAlreadyExists:      6,
	statusFailedPrecondition: 9,
	statusAborted:            10,
	statusInternal:           13,
}

// apiError is a failure that can be written as a whole HTTP response or folded
// into one batchWrite status entry.
type apiError struct {
	code   int
	status string
	msg    string
}

func invalidArgument(msg string) *apiError {
	return &apiError{code: http.StatusBadRequest, status: statusInvalidArgument, msg: msg}
}

func (e *apiError) write(w http.ResponseWriter) { writeError(w, e.code, e.status, e.msg) }

// rpcStatus is the wire form of google.rpc.Status.
type rpcStatus struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

func (e *apiError) rpc() rpcStatus { return rpcStatus{Code: rpcCodes[e.status], Message: e.msg} }
