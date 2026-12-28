package healthlake

import (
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

// writeErr writes err as errorTable answers it: by the exception name in its
// reason, else by its code.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}
