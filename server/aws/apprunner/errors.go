package apprunner

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	ardriver "github.com/stackshy/cloudemu/v2/services/apprunner/driver"
)

// errorTable holds the App Runner exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: ardriver.ExInvalidRequest},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: ardriver.ExInvalidRequest},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: ardriver.ExInvalidState},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: ardriver.ExInternalServerError},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: ardriver.ExServiceQuota},
	}})
}

// writeErr maps a driver error to the closest App Runner JSON error type. Errors
// tagged with a specific exception (via driver.APIError) take precedence so
// InvalidStateException / ResourceNotFoundException surface as themselves.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *ardriver.APIError
	if errors.As(err, &apiErr) {
		awsjson.WriteError(w, statusFor(apiErr.Exception), apiErr.Exception, cerrors.Message(err))

		return
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
