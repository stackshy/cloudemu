package apimanagement

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
