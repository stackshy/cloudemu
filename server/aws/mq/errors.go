package mq

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/mq/driver"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// errorTable holds the Amazon MQ exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/amazon-mq/latest/api-reference/brokers.html
func errorTable() wire.Table[awsjson.Entry] {
	shared := awsjson.RESTErrors()

	return awsjson.ByType(shared.With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Type: driver.ExNotFound},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.PermissionDenied:   shared.Codes[cerrors.PermissionDenied].Named("ForbiddenException"),
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: driver.ExInternal},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: driver.ExBadRequest},
		cerrors.Unauthenticated:    awsjson.Unauthorized(),
	}}))
}

// writeErr writes err as Amazon MQ answers it.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *driver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, nil)
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeErr(w, cerrors.New(cerrors.NotFound, "unsupported path: "+path))
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.New(cerrors.InvalidArgument, "method not allowed"))
}

// decodeBodyMap reads the request body into a map of raw fields. An empty body
// yields an empty map.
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

// writeJSON writes a 200 restJson1 success body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)

	_ = json.NewEncoder(w).Encode(v)
}
