package kendra

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	kendradriver "github.com/stackshy/cloudemu/v2/services/kendra/driver"
)

// errorTable holds the Kendra exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:     {Status: http.StatusBadRequest, Type: kendradriver.ExResourceAlreadyExist},
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: kendradriver.ExInternalServer},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: "ServiceQuotaExceededException"},
		cerrors.Aborted:           {Status: http.StatusBadRequest, Type: kendradriver.ExConflict},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			kendradriver.ExConflict,
			kendradriver.ExFeaturedConflict,
			kendradriver.ExResourceAlreadyExist,
			kendradriver.ExResourceInUse,
			kendradriver.ExResourceNotFound,
			kendradriver.ExValidation,
		},
		http.StatusInternalServerError: {
			kendradriver.ExInternalServer,
		},
	})})
}

// writeErr maps a driver error to the closest Kendra JSON error type. Errors
// tagged with a specific exception (via driver.APIError) take precedence so
// ValidationException / ResourceNotFoundException / ConflictException surface as
// themselves.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *kendradriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)

		if len(apiErr.ConflictingItems) > 0 {
			items := make([]map[string]string, len(apiErr.ConflictingItems))
			for i, c := range apiErr.ConflictingItems {
				items[i] = map[string]string{"QueryText": c.QueryText, "SetName": c.SetName, "SetId": c.SetID}
			}

			awsjson.WriteErrorFields(w, errorTable().Resolve(err), cerrors.Message(err),
				map[string]any{"ConflictingItems": items})

			return
		}
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
