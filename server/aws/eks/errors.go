package eks

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	eksdriver "github.com/stackshy/cloudemu/v2/services/eks/driver"
)

// Exceptions that answer more than one error.
const (
	excInvalidRequest = "InvalidRequestException"
)

const (
	excResourceInUse = "ResourceInUseException"
	excInvalidState  = "InvalidStateException"

	// reasonTagMethod is a method the tags path does not take.
	reasonTagMethod = "TagMethodNotAllowed"
)

// errorBody is the JSON body shape EKS returns for failures. The SDK reads
// the X-Amzn-ErrorType header for routing and falls back to the body's
// type/code field if absent.
type errorBody struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// errorTable holds the EKS exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/eks/latest/APIReference/CommonErrors.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.ByType(awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Type: excResourceInUse},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "InvalidParameterException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: excInvalidRequest},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "ServerException"},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "ResourceLimitExceededException"},
		cerrors.Aborted:            {Status: http.StatusConflict, Type: excResourceInUse},
	}, Reasons: map[string]awsjson.Entry{
		excInvalidState:                {Status: http.StatusBadRequest, Type: excInvalidState},
		eksdriver.ReasonBadRequest:     {Status: http.StatusBadRequest, Type: eksdriver.ReasonBadRequest},
		eksdriver.ReasonNotFound:       {Status: http.StatusNotFound, Type: eksdriver.ReasonNotFound},
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: "MethodNotAllowed"},
		reasonTagMethod:                {Status: http.StatusMethodNotAllowed, Type: excInvalidRequest},
		awsjson.ReasonNotSupported:     {Status: http.StatusNotImplemented, Type: excInvalidRequest},
	}}))
}

// writeErr writes err as EKS answers it. A provider error may name an exception
// its code does not: a cluster with node groups attached is
// ResourceInUseException.
func writeErr(w http.ResponseWriter, err error) {
	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, errorBody{Code: e.Type, Message: msg})
}
