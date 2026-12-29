package opensearch

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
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

// errorTable holds the OpenSearch Service exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/opensearch-service/latest/APIReference/API_CreateDomain.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.ByType(awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:          {Status: http.StatusConflict, Type: driver.ExResourceNotFound},
		cerrors.AlreadyExists:     {Status: http.StatusConflict, Type: driver.ExResourceAlreadyExists},
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: driver.ExInternal},
		cerrors.ResourceExhausted: {Status: http.StatusConflict, Type: driver.ExLimitExceeded},
	}, Reasons: map[string]awsjson.Entry{
		driver.ExInvalidPaginationToken: {Status: http.StatusBadRequest, Type: driver.ExInvalidPaginationToken},
		driver.ExDependencyFailure:      {Status: http.StatusFailedDependency, Type: driver.ExDependencyFailure},
		awsjson.ReasonMethodNotAllowed:  {Status: http.StatusMethodNotAllowed, Type: driver.ExValidation},
		awsjson.ReasonUnknownPath:       {Status: http.StatusNotFound, Type: driver.ExValidation},
	}}))
}

// dataErrors holds the answers of a domain endpoint, whose statuses are those of
// a REST API and not the ones of the OpenSearch Service exceptions.
func dataErrors() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.Internal:      {Status: http.StatusInternalServerError, Type: driver.ExInternal},
		cerrors.Unimplemented: {Status: http.StatusNotImplemented, Type: "NotImplementedException"},
	}, Reasons: map[string]awsjson.Entry{
		driver.ExDependencyFailure: {Status: http.StatusServiceUnavailable, Type: driver.ExDependencyFailure},
	}})
}

// writeErr writes err as OpenSearch Service answers it.
func writeErr(w http.ResponseWriter, err error) {
	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, errorBody{Type: e.Type, Message: msg})
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeErr(w, cerrors.NewReason(cerrors.NotFound, awsjson.ReasonUnknownPath, "unsupported path: "+path))
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
}

// decodeJSON decodes the request body into v. An empty body is treated as an
// empty object (many OpenSearch ops carry all input in the path).
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if err.Error() == "EOF" {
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
