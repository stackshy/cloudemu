package guardduty

import (
	"encoding/json"
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/guardduty/driver"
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

// errorTable holds the GuardDuty exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/guardduty/latest/APIReference/API_CreateDetector.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.ByType(awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: driver.ExInternal},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
	}, Reasons: map[string]awsjson.Entry{
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: driver.ExBadRequest},
		awsjson.ReasonUnknownPath:      {Status: http.StatusNotFound, Type: driver.ExBadRequest},
	}}))
}

// writeErr writes err as GuardDuty answers it.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *driver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, errorBody{Type: e.Type, Message: msg})
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeErr(w, cerrors.NewReason(cerrors.NotFound, awsjson.ReasonUnknownPath, "unsupported path: "+path))
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
}

// writeJSON writes a 200 restJson1 success body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)

	_ = json.NewEncoder(w).Encode(v)
}

// readBody reads and size-limits the request body, writing a BadRequestException
// on read failure. An empty body is returned as nil with ok=true.
func readBody(w http.ResponseWriter, r *http.Request) (body []byte, ok bool) {
	b, err := readAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "read body: "+err.Error()))

		return nil, false
	}

	return b, true
}
