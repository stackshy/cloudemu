package resourcegroupstaggingapi

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// errorTable holds the tagging API exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: errInvalidParameter},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: errInvalidParameter},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: errInvalidParameter},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: errInvalidParameter},
		cerrors.Throttled:          {Status: http.StatusBadRequest, Type: "ThrottledException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServiceException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			"ValidationException",
		},
	})})
}

// writeErr answers err as the tagging API does.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}
