package transfer

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	transferdriver "github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

// errorTable holds the Transfer Family exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:     {Status: http.StatusBadRequest, Type: transferdriver.ExResourceExists},
		cerrors.InvalidArgument:   {Status: http.StatusBadRequest, Type: transferdriver.ExInvalidRequest},
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: transferdriver.ExInternalService},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: transferdriver.ExThrottling},
		cerrors.Unavailable:       {Status: http.StatusServiceUnavailable, Type: "ServiceUnavailableException"},
		cerrors.Aborted:           {Status: http.StatusBadRequest, Type: "ConflictException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			transferdriver.ExInternalService,
			transferdriver.ExInvalidRequest,
			transferdriver.ExResourceExists,
			transferdriver.ExResourceNotFound,
			transferdriver.ExThrottling,
		},
	})})
}

// writeErr writes err as errorTable answers it: by the exception name in its
// reason, else by its code.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}
