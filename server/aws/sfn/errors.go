package sfn

import (
	"errors"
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

// writeErr maps a driver error to the closest Step Functions JSON error type.
// Errors tagged with a specific SFN exception (via driver.APIError) take
// precedence so distinct exceptions like StateMachineDoesNotExist /
// ExecutionAlreadyExists / InvalidArn surface as themselves.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *sfndriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
