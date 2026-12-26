package ecs

import (
	stderrors "errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// typeInvalidParameter answers more than one error.
const typeInvalidParameter = "InvalidParameterException"

// ecsExceptioner is implemented by driver errors that carry a precise ECS
// exception name (e.g. ClusterNotFoundException vs ServiceNotFoundException).
// The server prefers that name over the generic code-based mapping so the SDK
// resolves the operation-appropriate typed exception.
type ecsExceptioner interface {
	ECSException() string
}

// errorTable holds the ECS exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: "ClientException"},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: typeInvalidParameter},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: typeInvalidParameter},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: typeInvalidParameter},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "ServerException"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "ConflictException"},
	}})
}

// writeErr maps a canonical cloudemu error to the closest ECS exception. ECS
// uses AWS JSON 1.1, so the SDK keys off the "__type" body written by
// awsjson.WriteError to select the typed error.
func writeErr(w http.ResponseWriter, err error) {
	var ex ecsExceptioner
	if stderrors.As(err, &ex) {
		status := http.StatusBadRequest
		if cerrors.GetCode(err) == cerrors.Internal {
			status = http.StatusInternalServerError
		}

		awsjson.WriteError(w, status, ex.ECSException(), cerrors.Message(err))

		return
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
