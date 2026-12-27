package ecs

import (
	stderrors "errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// Exceptions that answer more than one error.
const (
	excClient   = "ClientException"
	excConflict = "ConflictException"
	excServer   = "ServerException"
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
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: excClient},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: typeInvalidParameter},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: typeInvalidParameter},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: typeInvalidParameter},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: excServer},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: excConflict},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			excClient,
			"ClusterContainsContainerInstancesException",
			"ClusterContainsServicesException",
			"ClusterContainsTasksException",
			"ClusterNotFoundException",
			excConflict,
			"InvalidParameterException",
			"ServiceDeploymentNotFoundException",
			"ServiceNotActiveException",
			"ServiceNotFoundException",
			"TaskSetNotFoundException",
			"UnsupportedFeatureException",
		},
		http.StatusInternalServerError: {excServer},
	})})
}

// failureErrorTable holds the exceptions of an operation that failed inside ECS,
// a 500 whatever the exception.
func failureErrorTable() wire.Table[awsjson.Entry] {
	return errorTable().With(wire.Table[awsjson.Entry]{Reasons: awsjson.Reasons(map[int][]string{
		http.StatusInternalServerError: {typeInvalidParameter},
	})})
}

// writeErr maps a canonical cloudemu error to the closest ECS exception. ECS
// uses AWS JSON 1.1, so the SDK keys off the "__type" body written by
// awsjson.WriteError to select the typed error.
func writeErr(w http.ResponseWriter, err error) {
	var ex ecsExceptioner
	if stderrors.As(err, &ex) {
		err = wire.WithReason(err, ex.ECSException())
	}

	errs := errorTable()
	if cerrors.GetCode(err) == cerrors.Internal {
		errs = failureErrorTable()
	}

	awsjson.WriteCErr(w, errs, err)
}
