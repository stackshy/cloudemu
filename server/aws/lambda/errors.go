package lambda

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

const (
	exceptionPrecondition = "PreconditionFailedException"
	exceptionThrottled    = "TooManyRequestsException"

	reasonReservedConcurrency = "ReservedFunctionConcurrentInvocationLimitExceeded"
)

// errorTable holds the Lambda exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/lambda/latest/api/CommonErrors.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Type: "ResourceConflictException"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "InvalidParameterValueException"},
		cerrors.FailedPrecondition: {Status: http.StatusPreconditionFailed, Type: exceptionPrecondition},
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Type: exceptionThrottled},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "ServiceException"},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "CodeStorageExceededException"},
		cerrors.Unavailable:        {Status: http.StatusServiceUnavailable, Type: "ServiceUnavailable"},
		cerrors.Aborted:            {Status: http.StatusPreconditionFailed, Type: exceptionPrecondition},
	}})
}

// throttleReasons holds the Reason a TooManyRequestsException names its limit
// with. A throttle without a documented reason is the caller's request rate.
// https://docs.aws.amazon.com/lambda/latest/api/API_Invoke.html#API_Invoke_Errors
func throttleReasons() wire.Table[string] {
	return wire.Table[string]{
		Codes:   map[cerrors.Code]string{cerrors.Throttled: "CallerRateLimitExceeded"},
		Reasons: map[string]string{reasonReservedConcurrency: reasonReservedConcurrency},
	}
}

// writeErr writes err as Lambda answers it. A throttle also says which limit it
// hit, so the SDK can tell a reserved-concurrency throttle from the others.
func writeErr(w http.ResponseWriter, err error) {
	e, msg := errorTable().Resolve(err), cerrors.Message(err)

	if e.Type != exceptionThrottled {
		writeError(w, e.Status, e.Type, msg)
		return
	}

	body := messageBody(e.Type, msg)
	body["Reason"] = throttleReasons().Resolve(err)

	awsjson.WriteRESTError(w, e.Status, e.Type, msg, body)
}

// writeError writes a Lambda error response with the given exception type.
func writeError(w http.ResponseWriter, status int, errType, msg string) {
	awsjson.WriteRESTError(w, status, errType, msg, messageBody(errType, msg))
}

// messageBody is the body every Lambda error has. Some exceptions name the
// message "message" and some "Message".
func messageBody(errType, msg string) map[string]string {
	return map[string]string{bodyType: errType, bodyMessage: msg, "message": msg}
}
