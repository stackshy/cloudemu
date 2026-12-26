package apimanagement

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure/apimanagement"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// errorTable holds the ARM codes of API Management that differ from the shared
// ones.
func errorTable() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Codes: map[cerrors.Code]azurearm.Entry{
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: "ValidationError"},
		cerrors.FailedPrecondition: {Status: http.StatusPreconditionFailed, Code: "PreconditionFailed"},
	}})
}

// writeErr maps a provider error onto APIM's ARM error codes: validation
// failures are 400 ValidationError, a stale If-Match is 412 PreconditionFailed,
// and the three service conflicts carry their specific 409 codes.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case errors.Is(err, apimanagement.ErrLocationMismatch):
		azurearm.WriteError(w, http.StatusConflict, "InvalidResourceLocation", msg)
	case errors.Is(err, apimanagement.ErrNameNotAvailable):
		azurearm.WriteError(w, http.StatusConflict, "ServiceAlreadyExists", msg)
	case errors.Is(err, apimanagement.ErrSoftDeleted):
		azurearm.WriteError(w, http.StatusConflict, "ServiceAlreadyExistsInSoftDeletedState", msg)
	case errors.Is(err, apimanagement.ErrTierNotSupported):
		azurearm.WriteError(w, http.StatusBadRequest, "MethodNotAllowedInPricingTier", msg)
	default:
		azurearm.WriteCErrFrom(w, errorTable(), err)
	}
}
