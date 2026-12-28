package timestreamwrite

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	tsdriver "github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
)

// errorTable holds the Timestream exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: tsdriver.ExInternalServer},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: tsdriver.ExServiceQuotaExceeded},
		cerrors.Aborted:           {Status: http.StatusBadRequest, Type: tsdriver.ExConflict},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			tsdriver.ExConflict,
			tsdriver.ExRejectedRecords,
			tsdriver.ExResourceNotFound,
			tsdriver.ExServiceQuotaExceeded,
			tsdriver.ExThrottling,
			tsdriver.ExValidation,
		},
		http.StatusInternalServerError: {
			tsdriver.ExInternalServer,
		},
	})})
}

// writeErr maps a driver error to the closest Timestream JSON error type.
// Errors tagged with a specific exception (via driver.APIError) take precedence
// so ValidationException / ResourceNotFoundException / ConflictException surface
// as themselves.
func writeErr(w http.ResponseWriter, err error) {
	var rejected *tsdriver.RejectedRecordsError
	if errors.As(err, &rejected) {
		awsjson.WriteErrorFields(w, errorTable().Reasons[tsdriver.ExRejectedRecords],
			"One or more records have been rejected. See RejectedRecords for details.",
			map[string]any{"RejectedRecords": rejectedToWire(rejected.Records)})

		return
	}

	var apiErr *tsdriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
