package kafka

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/kafka/driver"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// errorBody is the restJson1 error body. The SDK reads the X-Amzn-Errortype
// header to select a typed exception, falling back to the body's __type.
type errorBody struct {
	Type    string `json:"__type"`
	Message string `json:"message"`
}

// writeError writes a restJson1 error response with the given exception type.
func writeError(w http.ResponseWriter, status int, errType, msg string) {
	awsjson.WriteRESTError(w, status, errType, msg, errorBody{Type: errType, Message: msg})
}

// errorTable holds the MSK exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/msk/1.0/apireference/clusters.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.ByType(awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Type: driver.ExNotFound},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.PermissionDenied:   {Status: http.StatusForbidden, Type: driver.ExForbidden},
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Type: driver.ExTooManyRequests},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: driver.ExInternalServer},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.Unauthenticated:    {Status: http.StatusUnauthorized, Type: driver.ExUnauthorized},
	}}))
}

// writeErr writes err as MSK answers it.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *driver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	e := errorTable().Resolve(err)
	writeError(w, e.Status, e.Type, cerrors.Message(err))
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeError(w, http.StatusNotFound, driver.ExNotFound, "unsupported path: "+path)
}

func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, driver.ExBadRequest, "method not allowed")
}

// readBody reads and returns the request body (capped), or writes an error and
// returns ok=false. An empty body yields an empty slice.
func readBody(w http.ResponseWriter, r *http.Request) (body []byte, ok bool) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, driver.ExBadRequest, "read body: "+err.Error())

		return nil, false
	}

	return b, true
}

// decodeBody reads the body and unmarshals it into v. An empty body is treated
// as an empty object (many MSK ops carry input in the path/query).
func decodeBody(w http.ResponseWriter, r *http.Request, v any) (body []byte, ok bool) {
	b, ok := readBody(w, r)
	if !ok {
		return nil, false
	}

	if len(b) > 0 {
		if err := json.Unmarshal(b, v); err != nil {
			writeError(w, http.StatusBadRequest, driver.ExBadRequest, "invalid JSON: "+err.Error())

			return nil, false
		}
	}

	return b, true
}

// writeJSON writes a 200 restJson1 success body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)

	_ = json.NewEncoder(w).Encode(v)
}

// withNext adds a nextToken field to a response map when next is non-empty.
func withNext(m map[string]any, next string) map[string]any {
	if next != "" {
		m["nextToken"] = next
	}

	return m
}
