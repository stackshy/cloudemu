package globalaccelerator

import (
	"encoding/json"
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	gadriver "github.com/stackshy/cloudemu/v2/services/globalaccelerator/driver"
)

// contentTypeJSON11 is the AWS JSON 1.1 media type Global Accelerator speaks.
const contentTypeJSON11 = "application/x-amz-json-1.1"

// writeJSON writes a 200 AWS JSON 1.1 success body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON11)
	w.WriteHeader(http.StatusOK)

	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes an AWS JSON 1.1 error response. The SDK reads the __type
// member (and X-Amzn-Errortype header) to select a typed exception.
func writeError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", contentTypeJSON11)
	w.Header().Set("X-Amzn-Errortype", errType)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(map[string]string{
		"__type":  errType,
		"Message": msg,
	})
}

// statusForException returns the HTTP status the real API pairs with a Global
// Accelerator exception name. Every documented client exception is a 400 except
// InternalServiceErrorException.
func statusForException(exception string) int {
	if exception == gadriver.ExInternalService {
		return http.StatusInternalServerError
	}

	return http.StatusBadRequest
}

// errorTable holds the Global Accelerator exceptions that differ from the
// shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: gadriver.ExAcceleratorNotFound},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: gadriver.ExInvalidArgument},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: gadriver.ExInvalidArgument},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: gadriver.ExInternalService},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "ConflictException"},
	}})
}

// writeErr maps a driver error to the precise Global Accelerator exception.
// Tagged driver.APIError values are honored first so the exact exception name is
// preserved; untagged errors resolve through errorTable.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	var apiErr *gadriver.APIError
	if errors.As(err, &apiErr) {
		writeError(w, statusForException(apiErr.Exception), apiErr.Exception, msg)

		return
	}

	e := errorTable().Resolve(err)
	writeError(w, e.Status, e.Type, msg)
}
