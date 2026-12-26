package emr

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// errorTable holds the EMR exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: "InvalidRequestException"},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "InvalidRequestException"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "InvalidRequestException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "InvalidRequestException"},
	}})
}

// writeErr maps a store/validation error to the closest EMR JSON error type.
func writeErr(w http.ResponseWriter, err error) {
	var verr *driver.ValidationError
	if errors.As(err, &verr) {
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException", verr.Error())
		return
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
