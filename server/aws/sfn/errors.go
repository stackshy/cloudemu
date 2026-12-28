package sfn

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	sfndriver "github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// errorTable holds the Step Functions exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:          {Status: http.StatusBadRequest, Type: sfndriver.ExResourceNotFound},
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: "InternalError"},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: "ServiceQuotaExceededException"},
		cerrors.Aborted:           {Status: http.StatusBadRequest, Type: sfndriver.ExConflict},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			sfndriver.ExActivityAlreadyExists,
			sfndriver.ExActivityDoesNotExist,
			sfndriver.ExConflict,
			sfndriver.ExExecutionAlreadyExists,
			sfndriver.ExExecutionDoesNotExist,
			sfndriver.ExExecutionNotRedrivable,
			sfndriver.ExInvalidArn,
			sfndriver.ExInvalidDefinition,
			sfndriver.ExInvalidExecutionInput,
			sfndriver.ExInvalidName,
			sfndriver.ExInvalidOutput,
			sfndriver.ExInvalidToken,
			sfndriver.ExMissingRequiredParameter,
			sfndriver.ExResourceNotFound,
			sfndriver.ExStateMachineAlreadyExists,
			sfndriver.ExStateMachineDoesNotExist,
			sfndriver.ExStateMachineTypeNotSupported,
			sfndriver.ExTaskDoesNotExist,
			sfndriver.ExTaskTimedOut,
			sfndriver.ExTooManyTags,
			sfndriver.ExValidation,
		},
	})})
}

// writeErr writes err as errorTable answers it: by the exception name in its
// reason, else by its code.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}
