package kusto

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// mgmtErrors holds the codes of the Kusto management endpoint that differ from
// the shared ones.
// https://learn.microsoft.com/en-us/kusto/api/rest/response-http-status
func mgmtErrors() wire.Table[azurearm.DataPlaneEntry] {
	return azurearm.DataPlaneErrors().With(wire.Table[azurearm.DataPlaneEntry]{Codes: map[cerrors.Code]azurearm.DataPlaneEntry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: "EntityNotFound"},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: "EntityAlreadyExists"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: "BadRequest"},
	}, Reasons: map[string]azurearm.DataPlaneEntry{
		driver.ReasonEntityNotFound: {Status: http.StatusBadRequest, Code: "BadRequest_EntityNotFound"},
	}})
}

// WriteError writes an error the way the query endpoint does.
func WriteError(w http.ResponseWriter, err error) { writeMgmtError(w, err) }

// writeMgmtError maps a canonical error to the matching Kusto data-plane HTTP
// status and OneApiErrors body.
func writeMgmtError(w http.ResponseWriter, err error) {
	e := mgmtErrors().Resolve(err)
	writeDataError(w, e.Status, e.Code, cerrors.Message(err))
}
