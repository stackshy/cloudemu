package cognito

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	cognitodriver "github.com/stackshy/cloudemu/v2/services/cognito/driver"
)

// errorTable holds the Cognito exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: cognitodriver.ExInvalidParameter},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: cognitodriver.ExInvalidParameter},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: cognitodriver.ExInvalidParameter},
		cerrors.Throttled:          {Status: http.StatusBadRequest, Type: cognitodriver.ExTooManyRequests},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: cognitodriver.ExInternalError},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: cognitodriver.ExTooManyRequests},
	}})
}

// writeErr maps a driver error to the closest Cognito JSON error type. Errors
// tagged with a specific Cognito exception (via driver.APIError) take precedence
// so ResourceNotFoundException / InvalidParameterException surface as
// themselves.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *cognitodriver.APIError
	if errors.As(err, &apiErr) {
		awsjson.WriteError(w, http.StatusBadRequest, apiErr.Exception, cerrors.Message(err))

		return
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
