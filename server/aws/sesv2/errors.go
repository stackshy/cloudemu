package sesv2

import (
	"encoding/json"
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	sesdriver "github.com/stackshy/cloudemu/v2/services/sesv2/driver"
)

// Exceptions that answer more than one error.
const (
	excBadRequest = "BadRequestException"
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

// errorTable holds the SES exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/ses/latest/APIReference-V2/API_SendEmail.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.ByType(awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:          {Status: http.StatusNotFound, Type: "NotFoundException"},
		cerrors.AlreadyExists:     {Status: http.StatusBadRequest, Type: "AlreadyExistsException"},
		cerrors.InvalidArgument:   {Status: http.StatusBadRequest, Type: excBadRequest},
		cerrors.Throttled:         {Status: http.StatusTooManyRequests, Type: "TooManyRequestsException"},
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: "InternalServiceErrorException"},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: "LimitExceededException"},
	}, Reasons: map[string]awsjson.Entry{
		sesdriver.ExMessageRejected:    {Status: http.StatusBadRequest, Type: sesdriver.ExMessageRejected},
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: excBadRequest},
		awsjson.ReasonUnknownPath:      {Status: http.StatusNotFound, Type: excBadRequest},
	}}))
}

// writeErr writes err as SES answers it.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *sesdriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, errorBody{Type: e.Type, Message: msg})
}

func notFound(w http.ResponseWriter, path string) {
	writeErr(w, cerrors.NewReason(cerrors.NotFound, awsjson.ReasonUnknownPath, "unsupported path: "+path))
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
}

// decodeJSON decodes the request body into v. An empty body is treated as an
// empty object (several SES ops carry all input in the path).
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

// writeOK writes an empty success body, or the mapped error if err is non-nil.
func writeOK(w http.ResponseWriter, err error) {
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, struct{}{})
}

// writeJSON writes a 200 restJson1 success body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)
	encodeJSON(w, v)
}

// encodeJSON writes v as JSON without touching status/headers.
func encodeJSON(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}
