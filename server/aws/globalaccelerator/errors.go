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
func writeError(w http.ResponseWriter, e awsjson.Entry, msg string) {
	w.Header().Set("Content-Type", contentTypeJSON11)
	w.Header().Set("X-Amzn-Errortype", e.Type)
	w.WriteHeader(e.Status)

	_ = json.NewEncoder(w).Encode(map[string]string{
		"__type":  e.Type,
		"Message": msg,
	})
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
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			gadriver.ExAcceleratorNotDisabled, gadriver.ExAcceleratorNotFound, gadriver.ExAssociatedEndpointGroup,
			gadriver.ExAssociatedListenerFound, gadriver.ExEndpointGroupAlreadyExists, gadriver.ExEndpointGroupNotFound,
			gadriver.ExInvalidArgument, gadriver.ExInvalidPortRange, gadriver.ExLimitExceeded, gadriver.ExListenerNotFound,
		},
		http.StatusInternalServerError: {gadriver.ExInternalService},
	})})
}

// writeErr maps a driver error to the precise Global Accelerator exception.
// Tagged driver.APIError values are honored first so the exact exception name is
// preserved; untagged errors resolve through errorTable.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *gadriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	writeError(w, e, msg)
}
