package lambda

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// Exceptions that answer more than one error.
const (
	excInvalidRequest = "InvalidRequestException"
	excService        = "ServiceException"
)

const (
	exceptionPrecondition = "PreconditionFailedException"
	exceptionThrottled    = "TooManyRequestsException"

	// reasonCodeSigningMethod is a method the code signing path does not take.
	reasonCodeSigningMethod = "CodeSigningMethodNotAllowed"

	// reasonHandlerError is a function URL call whose handler failed.
	reasonHandlerError = "HandlerError"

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
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: excService},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "CodeStorageExceededException"},
		cerrors.Unavailable:        {Status: http.StatusServiceUnavailable, Type: "ServiceUnavailable"},
		cerrors.Aborted:            {Status: http.StatusPreconditionFailed, Type: exceptionPrecondition},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {"InvalidRequestContentException", "ValidationException"},
		http.StatusNotFound:   {"ProvisionedConcurrencyConfigNotFoundException", codeSigningConfigNotFound},
	})}).With(wire.Table[awsjson.Entry]{Reasons: map[string]awsjson.Entry{
		reasonHandlerError:             {Status: http.StatusBadGateway, Type: excService},
		reasonCodeSigningMethod:        {Status: http.StatusMethodNotAllowed, Type: "MethodNotAllowed"},
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: excInvalidRequest},
		awsjson.ReasonNotSupported:     {Status: http.StatusNotImplemented, Type: excInvalidRequest},
		awsjson.ReasonTooLarge:         {Status: http.StatusRequestEntityTooLarge, Type: "RequestEntityTooLargeException"},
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
	body := messageBody(e.Type, msg)

	if e.Type == exceptionThrottled {
		body["Reason"] = throttleReasons().Resolve(err)
	}

	awsjson.WriteRESTError(w, e, msg, body)
}

// messageBody is the body every Lambda error has. Some exceptions name the
// message "message" and some "Message".
func messageBody(errType, msg string) map[string]string {
	return map[string]string{bodyType: errType, bodyMessage: msg, "message": msg}
}
