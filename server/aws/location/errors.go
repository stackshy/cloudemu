package location

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/location/driver"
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

// errorTable holds the answers that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest:          {driver.ExValidation},
		http.StatusNotFound:            {driver.ExResourceNotFound},
		http.StatusConflict:            {driver.ExConflict},
		http.StatusTooManyRequests:     {driver.ExThrottling},
		http.StatusInternalServerError: {driver.ExInternalServer},
	})}).With(wire.Table[awsjson.Entry]{Reasons: map[string]awsjson.Entry{
		driver.ExAccessDenied:          awsjson.RESTErrors().Codes[cerrors.PermissionDenied],
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: driver.ExValidation},
	}})
}

// writeErr maps a driver error to the precise Location exception. Tagged
// driver.APIError values are honored first so the exact exception name is
// preserved; untagged errors resolve through the shared table.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *driver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, errorBody{Message: msg})
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeErr(w, cerrors.New(cerrors.NotFound, "unsupported path: "+path))
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
}

// decodeBody unmarshals the request body into v. An empty body is accepted and
// leaves v at its zero value.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}

		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error()))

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
