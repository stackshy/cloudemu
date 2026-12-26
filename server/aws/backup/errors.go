package backup

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// errorBody is the restJson1 error body. The SDK reads the X-Amzn-Errortype
// header to select a typed exception.
type errorBody struct {
	Message string `json:"Message"`
}

// writeError writes a restJson1 error response with the given exception type.
func writeError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.Header().Set("X-Amzn-Errortype", errType)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(errorBody{Message: msg})
}

// statusForException returns the HTTP status for an AWS Backup exception name.
// Backup returns 400 for its typed client exceptions (including NotFound).
func statusForException(exception string) int {
	switch exception {
	case driver.ExServiceUnavail:
		return http.StatusInternalServerError
	case driver.ExResourceNotFound, driver.ExAlreadyExists, driver.ExInvalidParameter,
		driver.ExInvalidRequest, driver.ExMissingParameter, driver.ExLimitExceeded:
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

// errorTable holds the Backup exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: driver.ExResourceNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: driver.ExAlreadyExists},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: driver.ExInvalidParameter},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: driver.ExInvalidRequest},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: driver.ExServiceUnavail},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: driver.ExLimitExceeded},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "ConflictException"},
	}})
}

// writeErr maps a driver error to the precise AWS Backup exception. Tagged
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

func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, driver.ExInvalidParameter, "method not allowed")
}

// decodeBody unmarshals the request body into v. An empty body is accepted and
// leaves v at its zero value.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}

		writeError(w, http.StatusBadRequest, driver.ExInvalidParameter, "invalid JSON: "+err.Error())

		return false
	}

	return true
}

// writeJSON writes a 200 restJson1 success body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)

	_ = json.NewEncoder(w).Encode(v)
}

// writeEmpty writes a 200 response with an empty JSON object, used by the
// operations that return no body.
func writeEmpty(w http.ResponseWriter) {
	writeJSON(w, struct{}{})
}
