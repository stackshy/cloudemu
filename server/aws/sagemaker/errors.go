package sagemaker

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/sagemaker/driver"
)

// errorTable holds the SageMaker exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: driver.ExResourceNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: driver.ExValidation},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: driver.ExValidation},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: driver.ExResourceLimitExceeded},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: driver.ExConflict},
	}})
}

// runtimeErrorTable holds the exceptions of the runtime endpoint, which
// answers every caller fault about the endpoint as a ValidationError.
func runtimeErrorTable() wire.Table[awsjson.Entry] {
	validation := awsjson.Entry{Status: http.StatusBadRequest, Type: "ValidationError"}

	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           validation,
		cerrors.AlreadyExists:      validation,
		cerrors.InvalidArgument:    validation,
		cerrors.FailedPrecondition: validation,
	}})
}

// writeDriverError maps a driver error to the closest SageMaker exception and
// HTTP status. SageMaker uses awsJson1_1, so the SDK keys off X-Amzn-ErrorType
// (written by awsjson.WriteError) to pick the typed error.
//
// An error tagged with driver.APIError keeps its exact exception name. Creating
// a resource that already exists is a ValidationException in real SageMaker
// ("Cannot create already existing ..."); ResourceInUse is reserved for
// deleting or changing a resource that something still depends on.
func writeDriverError(w http.ResponseWriter, err error) {
	if ex, ok := driver.ExceptionOf(err); ok {
		awsjson.WriteError(w, http.StatusBadRequest, ex, cerrors.Message(err))

		return
	}

	if _, ok := w.(notFoundAsValidation); ok && cerrors.IsNotFound(err) {
		writeNotFoundAsValidation(w, err)

		return
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
