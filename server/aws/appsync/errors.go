package appsync

import (
	"encoding/json"
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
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

// errorTable holds the AppSync exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Type: driver.ExNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: driver.ExInternalFailure},
		cerrors.ResourceExhausted:  {Status: http.StatusTooManyRequests, Type: "LimitExceededException"},
		cerrors.Aborted:            {Status: http.StatusConflict, Type: driver.ExConcurrentMod},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest:          {driver.ExAPIKeyValidity, driver.ExBadRequest},
		http.StatusNotFound:            {driver.ExNotFound},
		http.StatusConflict:            {driver.ExConcurrentMod},
		http.StatusInternalServerError: {driver.ExInternalFailure},
	})}).With(wire.Table[awsjson.Entry]{Reasons: map[string]awsjson.Entry{
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: driver.ExBadRequest},
	}})
}

// writeErr maps a driver error to the precise AppSync exception. Tagged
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

// decodeBodyMap reads the request body into a map of raw fields. An empty body
// yields an empty map (many AppSync ops carry input in the path).
func decodeBodyMap(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	out := map[string]json.RawMessage{}

	if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
		if err.Error() == "EOF" {
			return out, true
		}

		writeErr(w, cerrors.New(cerrors.AlreadyExists, "invalid JSON: "+err.Error()))

		return nil, false
	}

	return out, true
}

// writeJSON writes a 200 restJson1 success body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)

	_ = json.NewEncoder(w).Encode(v)
}

// withNext adds a nextToken field to a response map when non-empty.
func withNext(body map[string]any, next string) map[string]any {
	if next != "" {
		body["nextToken"] = next
	}

	return body
}
