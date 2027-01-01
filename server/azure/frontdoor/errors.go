package frontdoor

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// errorTable: Azure answers a dependency refusal (an origin group a route uses, the
// last enabled origin of such a group, a route conflict) with 400 BadRequest.
func errorTable() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Codes: map[cerrors.Code]azurearm.Entry{
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: "BadRequest"},
	}})
}

// putErrors: the only thing a create can't find is its parent.
func putErrors() wire.Table[azurearm.Entry] {
	return errorTable().With(wire.Table[azurearm.Entry]{Codes: map[cerrors.Code]azurearm.Entry{
		cerrors.NotFound: {Status: http.StatusNotFound, Code: "ParentResourceNotFound"},
	}})
}

func writeErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, errorTable(), err)
}

func writePutErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, putErrors(), err)
}
