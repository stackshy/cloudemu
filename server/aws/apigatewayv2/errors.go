package apigatewayv2

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

const (
	excBadRequest      = "BadRequestException"
	excTooManyRequests = "TooManyRequestsException"
)

// errorTable holds the API Gateway v2 exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/apigatewayv2/latest/api-reference/apis.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Type: "NotFoundException"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: excBadRequest},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: excBadRequest},
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Type: excTooManyRequests},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServerErrorException"},
		cerrors.ResourceExhausted:  {Status: http.StatusTooManyRequests, Type: excTooManyRequests},
	}, Reasons: map[string]awsjson.Entry{
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: "BadRequestException"},
		awsjson.ReasonTooLarge:         {Status: http.StatusRequestEntityTooLarge, Type: "RequestEntityTooLargeException"},
		awsjson.ReasonNotSupported:     {Status: http.StatusNotImplemented, Type: "NotImplementedException"},
	}})
}

// writeErr writes err as API Gateway v2 answers it.
func writeErr(w http.ResponseWriter, err error) {
	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, map[string]string{"message": msg, "Message": msg})
}
