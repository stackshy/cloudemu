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
	}})
}

// writeErr writes err as API Gateway v2 answers it.
func writeErr(w http.ResponseWriter, err error) {
	e := errorTable().Resolve(err)
	writeError(w, e.Status, e.Type, cerrors.Message(err))
}

// writeError writes a restJson1 error response with the given exception type.
func writeError(w http.ResponseWriter, status int, errType, msg string) {
	awsjson.WriteRESTError(w, status, errType, msg, map[string]string{"message": msg, "Message": msg})
}
