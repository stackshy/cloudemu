package cognito

import (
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
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			cognitodriver.ExAliasExists,
			cognitodriver.ExCodeMismatch,
			cognitodriver.ExExpiredCode,
			cognitodriver.ExGroupExists,
			cognitodriver.ExInternalError,
			cognitodriver.ExInvalidParameter,
			cognitodriver.ExInvalidPassword,
			cognitodriver.ExLimitExceeded,
			cognitodriver.ExNotAuthorized,
			cognitodriver.ExPasswordResetRequired,
			cognitodriver.ExResourceNotFound,
			cognitodriver.ExTooManyRequests,
			cognitodriver.ExUnauthorized,
			cognitodriver.ExUnsupportedOperation,
			cognitodriver.ExUnsupportedTokenType,
			cognitodriver.ExUnsupportedUserState,
			cognitodriver.ExUserNotConfirmed,
			cognitodriver.ExUserNotFound,
			cognitodriver.ExUsernameExists,
		},
	})})
}

// writeErr writes err as errorTable answers it: by the exception name in its
// reason, else by its code.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}
