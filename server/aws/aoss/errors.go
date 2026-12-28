package aoss

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	aossdriver "github.com/stackshy/cloudemu/v2/services/aoss/driver"
)

// errorTable holds the OpenSearch Serverless exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: aossdriver.ExInternalServer},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: aossdriver.ExServiceQuotaExceeded},
		cerrors.Aborted:           {Status: http.StatusBadRequest, Type: aossdriver.ExConflict},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			aossdriver.ExConflict,
			aossdriver.ExResourceNotFound,
			aossdriver.ExServiceQuotaExceeded,
			aossdriver.ExValidation,
		},
		http.StatusInternalServerError: {
			aossdriver.ExInternalServer,
		},
	})})
}

// writeErr writes err as errorTable answers it: by the exception name in its
// reason, else by its code.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}
