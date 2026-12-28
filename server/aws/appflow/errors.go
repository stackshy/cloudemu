package appflow

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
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
		http.StatusBadRequest:          {driver.ExConnectorServer, driver.ExUnsupportedOp, driver.ExValidation},
		http.StatusNotFound:            {driver.ExResourceNotFound},
		http.StatusConflict:            {driver.ExConflict},
		http.StatusInternalServerError: {driver.ExInternalServer},
	})}).With(wire.Table[awsjson.Entry]{Reasons: map[string]awsjson.Entry{
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: driver.ExValidation},
	}})
}

// writeErr maps a driver error to the precise AppFlow exception. Tagged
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
// yields an empty map (e.g. ListFlows with no parameters).
func decodeBodyMap(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	out := map[string]json.RawMessage{}

	if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
		if errors.Is(err, io.EOF) {
			return out, true
		}

		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error()))

		return nil, false
	}

	return out, true
}

// decodeJSON decodes the request body directly into v. An empty body is treated
// as an empty object.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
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

// unmarshalBody re-marshals the raw request map into a typed struct, so both the
// modeled fields and the Extra passthrough derive from one decode.
func unmarshalBody(w http.ResponseWriter, raw map[string]json.RawMessage, v any) bool {
	b, err := json.Marshal(raw)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error()))

		return false
	}

	if err := json.Unmarshal(b, v); err != nil {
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

// withNext adds a nextToken field to a response map when non-empty.
func withNext(body map[string]any, next string) map[string]any {
	if next != "" {
		body["nextToken"] = next
	}

	return body
}
