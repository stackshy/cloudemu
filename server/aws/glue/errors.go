package glue

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	gluedriver "github.com/stackshy/cloudemu/v2/services/glue/driver"
)

// errorTable holds the Glue exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: gluedriver.ExEntityNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: gluedriver.ExAlreadyExists},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: gluedriver.ExInvalidInput},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: gluedriver.ExConcurrentModification},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: gluedriver.ExInternalService},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: gluedriver.ExResourceNumberLimit},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			gluedriver.ExAlreadyExists,
			gluedriver.ExConcurrentModification,
			gluedriver.ExConditionCheckFailure,
			gluedriver.ExCrawlerNotRunning,
			gluedriver.ExEntityNotFound,
			gluedriver.ExInternalService,
			gluedriver.ExInvalidInput,
			gluedriver.ExResourceNumberLimit,
			gluedriver.ExSchemaVersionParseNotFound,
			gluedriver.ExVersionMismatch,
		},
	})})
}

// writeErr maps a driver error to the closest Glue JSON error type. Errors
// tagged with a specific Glue exception (via driver.APIError) take precedence so
// distinct exceptions like EntityNotFoundException / AlreadyExistsException /
// InvalidInputException surface as themselves rather than a generic code map.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *gluedriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
