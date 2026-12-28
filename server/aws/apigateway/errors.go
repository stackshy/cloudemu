package apigateway

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// Exceptions that answer more than one error.
const (
	excAPIGateway = "ApiGatewayException"
	excForbidden  = "ForbiddenException"
)

const excBadRequest = "BadRequestException"

// reasonImportTooLarge is an API definition over the import limit.
const reasonImportTooLarge = "ImportTooLarge"

// errorTable holds the API Gateway exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/apigateway/latest/api/API_CreateRestApi.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Type: "NotFoundException"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: excBadRequest},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: excBadRequest},
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Type: "TooManyRequestsException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: excAPIGateway},
		cerrors.ResourceExhausted:  {Status: http.StatusTooManyRequests, Type: "LimitExceededException"},
		cerrors.Unauthenticated:    awsjson.Unauthorized(),
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadGateway: {excAPIGateway},
	})}).With(wire.Table[awsjson.Entry]{Reasons: map[string]awsjson.Entry{
		excForbidden:                   awsjson.RESTErrors().Codes[cerrors.PermissionDenied].Named(excForbidden),
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: "BadRequestException"},
		reasonImportTooLarge:           {Status: http.StatusRequestEntityTooLarge, Type: excBadRequest},
		awsjson.ReasonTooLarge:         {Status: http.StatusRequestEntityTooLarge, Type: "RequestEntityTooLargeException"},
	}})
}

// writeErr writes err as API Gateway answers it.
func writeErr(w http.ResponseWriter, err error) {
	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, map[string]string{"message": msg, "Message": msg})
}
