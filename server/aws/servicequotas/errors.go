package servicequotas

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// errorTable holds the Service Quotas exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: "NoSuchResourceException"},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "ResourceAlreadyExistsException"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "IllegalArgumentException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "InvalidResourceStateException"},
		cerrors.Throttled:          {Status: http.StatusBadRequest, Type: "TooManyRequestsException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "ServiceException"},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "QuotaExceededException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			driver.ReasonValidation, driver.ReasonInvalidPageToken, driver.ReasonTooManyTags, driver.ReasonTagPolicyViolation,
			driver.ReasonTemplateNotInUse, driver.ReasonTemplateRegionNotValid,
		},
	})})
}

// writeErr maps a registry/validation error to the closest Service Quotas JSON
// error type.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}
