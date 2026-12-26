package efs

import (
	"encoding/json"
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/efs/driver"
)

const (
	excValidation = "ValidationException"
	excConflict   = "ConflictException"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// errorBody is the restJson1 error body. The SDK reads the X-Amzn-Errortype
// header to select a typed exception, falling back to the body's __type.
// FileSystemId is set on a FileSystemAlreadyExists error so the SDK exception's
// FileSystemId member is populated for idempotent CreateFileSystem retries.
type errorBody struct {
	Type         string `json:"__type"`
	ErrorCode    string `json:"ErrorCode"`
	Message      string `json:"Message"`
	FileSystemID string `json:"FileSystemId,omitempty"`
}

// genericErrorType is the X-Amzn-Errortype EFS uses for protocol-level errors
// (bad path, method, JSON body, pagination token) that carry no per-resource
// typed exception.
const genericErrorType = "BadRequest"

// writeError writes a restJson1 error response for a protocol-level fault. EFS
// error bodies carry both ErrorCode and Message; the header selects the typed
// exception (always BadRequest here).
func writeError(w http.ResponseWriter, status int, msg string) {
	writeErrorBody(w, status, genericErrorType,
		errorBody{Type: genericErrorType, ErrorCode: genericErrorType, Message: msg})
}

func writeErrorBody(w http.ResponseWriter, status int, errType string, body errorBody) {
	awsjson.WriteRESTError(w, status, errType, body.Message, body)
}

// errorTable holds the EFS errors of a file system, the resource most calls name.
// A limit is a 403, as a denied call is.
// https://docs.aws.amazon.com/efs/latest/ug/API_CreateFileSystem.html
func errorTable() wire.Table[awsjson.Entry] {
	shared := awsjson.RESTErrors()

	return shared.With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Type: "FileSystemNotFound"},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Type: "FileSystemAlreadyExists"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "BadRequest"},
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Type: "FileSystemInUse"},
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Type: "TooManyRequests"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServerError"},
		cerrors.ResourceExhausted:  shared.Codes[cerrors.PermissionDenied].Named("FileSystemLimitExceeded"),
	}})
}

// kindErrors holds the errors a resource kind names after itself.
func kindErrors(kind string) wire.Table[awsjson.Entry] {
	switch kind {
	case driver.KindMountTarget:
		return wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
			cerrors.NotFound:      {Status: http.StatusNotFound, Type: "MountTargetNotFound"},
			cerrors.AlreadyExists: {Status: http.StatusConflict, Type: "MountTargetConflict"},
		}}
	case driver.KindAccessPoint:
		return wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
			cerrors.NotFound:          {Status: http.StatusNotFound, Type: "AccessPointNotFound"},
			cerrors.ResourceExhausted: awsjson.RESTErrors().Codes[cerrors.PermissionDenied].Named("AccessPointLimitExceeded"),
		}}
	case driver.KindPolicy:
		return wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
			cerrors.NotFound: {Status: http.StatusNotFound, Type: "PolicyNotFound"},
		}}
	case driver.KindReplication:
		return wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
			cerrors.NotFound:      {Status: http.StatusNotFound, Type: "ReplicationNotFound"},
			cerrors.AlreadyExists: {Status: http.StatusConflict, Type: "ReplicationAlreadyExists"},
		}}
	case driver.KindAvailabilityZone:
		return wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
			cerrors.InvalidArgument: {Status: http.StatusBadRequest, Type: "AvailabilityZonesMismatch"},
		}}
	case driver.KindFileSystemState:
		return wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
			cerrors.FailedPrecondition: {Status: http.StatusConflict, Type: "IncorrectFileSystemLifeCycleState"},
		}}
	case driver.KindValidation:
		return wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
			cerrors.InvalidArgument: {Status: http.StatusBadRequest, Type: excValidation},
			cerrors.AlreadyExists:   {Status: http.StatusBadRequest, Type: excValidation},
		}}
	case driver.KindConflict:
		return wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
			cerrors.AlreadyExists:      {Status: http.StatusConflict, Type: excConflict},
			cerrors.FailedPrecondition: {Status: http.StatusConflict, Type: excConflict},
		}}
	default:
		return wire.Table[awsjson.Entry]{}
	}
}

// writeErr maps a canonical cloudemu error to the precise EFS exception, using
// the resource kind carried by driver.ResourceError when present.
func writeErr(w http.ResponseWriter, err error) {
	kind := ""
	resourceID := ""

	var re *driver.ResourceError
	if errors.As(err, &re) {
		kind = re.Kind
		resourceID = re.ResourceID
	}

	e := errorTable().With(kindErrors(kind)).Resolve(err)

	body := errorBody{Type: e.Type, ErrorCode: e.Type, Message: cerrors.Message(err)}
	if kind == driver.KindFileSystem {
		body.FileSystemID = resourceID
	}

	writeErrorBody(w, e.Status, e.Type, body)
}

func notFound(w http.ResponseWriter, path string) {
	writeError(w, http.StatusNotFound, "unsupported path: "+path)
}

func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

// decodeJSON decodes the request body into v. An empty body is treated as an
// empty object (several EFS ops carry all input in the path).
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if err.Error() == "EOF" {
			return true
		}

		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())

		return false
	}

	return true
}

// writeJSON writes a 200 restJson1 success body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)
	encodeJSON(w, v)
}

// encodeJSON writes v as JSON without touching status/headers, for callers that
// have already written a non-200 success status (e.g. 201 Created).
func encodeJSON(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}

// writeStatus writes an empty body with a specific status (e.g. 204 for
// CreateMountTarget-less deletes). Most EFS deletes return 204 No Content.
func writeStatus(w http.ResponseWriter, status int) {
	w.WriteHeader(status)
}
