package eks

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

const (
	excResourceInUse = "ResourceInUseException"
	excInvalidState  = "InvalidStateException"
)

// errorBody is the JSON body shape EKS returns for failures. The SDK reads
// the X-Amzn-ErrorType header for routing and falls back to the body's
// type/code field if absent.
type errorBody struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// writeError writes a restJson1 error response with the given exception type.
func writeError(w http.ResponseWriter, status int, errType, msg string) {
	awsjson.WriteRESTError(w, status, errType, msg, errorBody{Code: errType, Message: msg})
}

// errorTable holds the EKS exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/eks/latest/APIReference/CommonErrors.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.ByType(awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Type: excResourceInUse},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "InvalidParameterException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "InvalidRequestException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "ServerException"},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "ResourceLimitExceededException"},
		cerrors.Aborted:            {Status: http.StatusConflict, Type: excResourceInUse},
	}, Reasons: map[string]awsjson.Entry{
		excInvalidState: {Status: http.StatusBadRequest, Type: excInvalidState},
	}}))
}

// writeErr writes err as EKS answers it. A provider error may name an exception
// its code does not: a cluster with node groups attached is
// ResourceInUseException.
func writeErr(w http.ResponseWriter, err error) {
	var ex interface{ EKSException() string }
	if errors.As(err, &ex) {
		err = wire.WithReason(err, ex.EKSException())
	}

	e := errorTable().Resolve(err)
	writeError(w, e.Status, e.Type, cerrors.Message(err))
}
