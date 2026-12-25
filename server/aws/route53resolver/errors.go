package route53resolver

import (
	stderrors "errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

// writeErr maps a canonical cloudemu error to the closest Route 53 Resolver
// exception. The service uses AWS JSON 1.1, so the SDK keys off the "__type"
// body written by awsjson.WriteError to select the typed error.
func writeErr(w http.ResponseWriter, err error) {
	msg := wireMessage(err)

	var typed *driver.TypedError
	if stderrors.As(err, &typed) {
		awsjson.WriteError(w, http.StatusBadRequest, typed.Exception, msg)

		return
	}

	switch {
	case cerrors.IsNotFound(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ResourceNotFoundException", msg)
	case cerrors.IsAlreadyExists(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ResourceExistsException", msg)
	case cerrors.IsInvalidArgument(err):
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidParameterException", msg)
	case cerrors.IsFailedPrecondition(err):
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidRequestException", msg)
	case cerrors.IsThrottled(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ThrottlingException", msg)
	case cerrors.IsPermissionDenied(err):
		awsjson.WriteError(w, http.StatusBadRequest, "AccessDeniedException", msg)
	default:
		awsjson.WriteError(w, http.StatusInternalServerError, "InternalServiceErrorException", msg)
	}
}

// wireMessage returns the bare error message, stripping the internal
// "<Code>: " prefix that cerrors.Error.Error() adds, so the SDK-surfaced
// message reads like real AWS.
func wireMessage(err error) string {
	var ce *cerrors.Error
	if stderrors.As(err, &ce) {
		return ce.Message
	}

	return err.Error()
}
