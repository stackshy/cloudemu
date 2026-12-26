package kinesisvideo

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/kinesisvideo/driver"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// errorBody is the restJson1 error body. The SDK reads the X-Amzn-Errortype
// header to select a typed exception.
type errorBody struct {
	Message string `json:"message"`
}

// writeError writes a restJson1 error response with the given exception type.
func writeError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.Header().Set("X-Amzn-Errortype", errType)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(errorBody{Message: msg})
}

// statusForException returns the HTTP status for a Kinesis Video exception name.
func statusForException(exception string) int {
	switch exception {
	case driver.ExResourceNotFound:
		return http.StatusNotFound
	case driver.ExResourceInUse:
		return http.StatusConflict
	case driver.ExInvalidArgument, driver.ExInvalidResourceFormat, driver.ExVersionMismatch, driver.ExTagsPerResourceExceeded:
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

// errorTable holds the Kinesis Video exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Type: driver.ExResourceInUse},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: driver.ExInvalidArgument},
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Type: driver.ExResourceInUse},
		cerrors.Throttled:          {Status: http.StatusBadRequest, Type: "ClientLimitExceededException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalFailure"},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "AccountStreamLimitExceededException"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: driver.ExVersionMismatch},
	}})
}

// writeErr maps a driver error to the precise Kinesis Video exception. Tagged
// driver.APIError values are honored first so the exact exception name is
// preserved; untagged errors resolve through the shared table.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	var apiErr *driver.APIError
	if errors.As(err, &apiErr) {
		writeError(w, statusForException(apiErr.Exception), apiErr.Exception, msg)

		return
	}

	e := errorTable().Resolve(err)
	writeError(w, e.Status, e.Type, msg)
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeError(w, http.StatusNotFound, driver.ExResourceNotFound, "unsupported path: "+path)
}

// decodeBody unmarshals the request body into v. An empty body is accepted and
// leaves v at its zero value.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}

		writeError(w, http.StatusBadRequest, driver.ExInvalidArgument, "invalid JSON: "+err.Error())

		return false
	}

	return true
}

// writeJSON writes a 200 restJson1 success body. Every Kinesis Video operation
// responds 200 on success (there is no async 202 create), so the status is
// fixed.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)

	_ = json.NewEncoder(w).Encode(v)
}
