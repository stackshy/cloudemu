package resourcegroups

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
)

// errorTable holds the answers that differ from ARM's shared ones: a missing
// group has its own code, and a refused write or move is the conflict its reason
// names.
func errorTable() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{
		Codes: map[cerrors.Code]azurearm.Entry{
			cerrors.NotFound: {Status: http.StatusNotFound, Code: "ResourceGroupNotFound"},
		},
		Reasons: map[string]azurearm.Entry{
			driver.ReasonBeingDeleted:     {Status: http.StatusConflict, Code: driver.ReasonBeingDeleted},
			driver.ReasonBeingMoved:       {Status: http.StatusConflict, Code: driver.ReasonBeingMoved},
			driver.ReasonInvalidLocation:  {Status: http.StatusConflict, Code: driver.ReasonInvalidLocation},
			driver.ReasonInvalidMove:      {Status: http.StatusBadRequest, Code: driver.ReasonInvalidMove},
			driver.ReasonMoveNotSupported: {Status: http.StatusConflict, Code: driver.ReasonMoveNotSupported},
			driver.ReasonMoveValidation:   {Status: http.StatusConflict, Code: driver.ReasonMoveValidation},
			driver.ReasonResourceNotFound: {Status: http.StatusNotFound, Code: driver.ReasonResourceNotFound},
			driver.ReasonScopeLocked:      {Status: http.StatusConflict, Code: driver.ReasonScopeLocked},
		},
	})
}

// WriteErr answers with an error of the resource group provider.
func WriteErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, errorTable(), err)
}
