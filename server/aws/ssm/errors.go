package ssm

import (
	stderrors "errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// errorTable holds the SSM exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: "ParameterNotFound"},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "ParameterAlreadyExists"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "ValidationException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServerError"},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "ParameterLimitExceeded"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "TooManyUpdates"},
	}})
}

// writeErr maps canonical cloudemu errors to SSM JSON error responses. SSM
// returns errors as HTTP 400 with a "__type" body the SDK maps to a typed
// exception.
func writeErr(w http.ResponseWriter, err error) {
	// A provider error may name its exact SSM exception (InvalidDocument,
	// InvalidInstanceId, ...). The code mapping below only fits Parameter Store.
	var ex interface {
		SSMException() (string, int)
	}

	if stderrors.As(err, &ex) {
		name, status := ex.SSMException()
		awsjson.WriteError(w, status, name, cerrors.Message(err))

		return
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
