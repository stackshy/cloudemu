package emr

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// typeInvalidRequest answers more than one error.
const typeInvalidRequest = "InvalidRequestException"

// errorTable holds the EMR exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: typeInvalidRequest},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: typeInvalidRequest},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: typeInvalidRequest},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: typeInvalidRequest},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			"ValidationException",
		},
	})})
}

// writeErr maps a store/validation error to the closest EMR JSON error type.
func writeErr(w http.ResponseWriter, err error) {
	var verr *driver.ValidationError
	if errors.As(err, &verr) {
		awsjson.WriteCErr(w, errorTable(), cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", verr.Error()))
		return
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
