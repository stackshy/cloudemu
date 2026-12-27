package healthlake

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	hldriver "github.com/stackshy/cloudemu/v2/services/healthlake/driver"
)

// errorTable holds the HealthLake exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: hldriver.ExInternalServer},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: hldriver.ExServiceQuotaExceeded},
		cerrors.Aborted:           {Status: http.StatusBadRequest, Type: hldriver.ExConflict},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			hldriver.ExAccessDenied,
			hldriver.ExConflict,
			hldriver.ExResourceNotFound,
			hldriver.ExServiceQuotaExceeded,
			hldriver.ExThrottling,
			hldriver.ExValidation,
		},
		http.StatusInternalServerError: {
			hldriver.ExInternalServer,
		},
	})})
}

// writeErr maps a driver error to the closest HealthLake JSON error type. Errors
// tagged with a specific exception (via driver.APIError) take precedence so
// ValidationException / ResourceNotFoundException surface as themselves.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *hldriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
