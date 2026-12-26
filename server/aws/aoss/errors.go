package aoss

import (
	"errors"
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
	}})
}

// writeErr maps a driver error to the closest OpenSearch Serverless JSON error
// type. Errors tagged with a specific exception (via driver.APIError) take
// precedence so ValidationException / ResourceNotFoundException /
// ConflictException surface as themselves.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *aossdriver.APIError
	if errors.As(err, &apiErr) {
		awsjson.WriteError(w, statusFor(apiErr.Exception), apiErr.Exception, cerrors.Message(err))

		return
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
