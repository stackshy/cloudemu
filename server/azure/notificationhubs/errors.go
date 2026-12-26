package notificationhubs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// putErrors holds the ARM codes of a rejected PUT that differ from the shared
// ones.
func putErrors() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Codes: map[cerrors.Code]azurearm.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: "ParentResourceNotFound"},
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Code: "InvalidResourceLocation"},
	}})
}

// writePutErr maps a rejected PUT: a hub without its namespace is
// ParentResourceNotFound and a changed location is InvalidResourceLocation.
func writePutErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, putErrors(), err)
}
